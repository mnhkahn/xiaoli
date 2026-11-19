package admin

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type mobileFile struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	MIME  string `json:"mime"`
	Bytes int64  `json:"bytes"`
	URL   string `json:"url"`
}

const mobileFileLimit = 8 << 20
const mobileTextLimit = 64000

func documentText(ctx context.Context, path, name string) (string, string, error) {
	extension := strings.ToLower(filepath.Ext(name))
	var text, mime string
	switch extension {
	case ".pdf":
		mime = "application/pdf"
		task, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		command := exec.CommandContext(task, "pdftotext", "-layout", "-nopgbrk", path, "-")
		stdout, err := command.StdoutPipe()
		if err != nil {
			return "", "", err
		}
		if err = command.Start(); err != nil {
			return "", "", fmt.Errorf("PDF 解析器不可用")
		}
		data, readErr := io.ReadAll(io.LimitReader(stdout, mobileTextLimit*4+1))
		if len(data) > mobileTextLimit*4 {
			_ = command.Process.Kill()
		}
		waitErr := command.Wait()
		if readErr != nil || waitErr != nil {
			return "", "", fmt.Errorf("无法提取 PDF 文字；扫描件请发送图片")
		}
		text = string(data)
	case ".docx", ".xlsx":
		z, err := zip.OpenReader(path)
		if err != nil {
			return "", "", fmt.Errorf("文档格式无效")
		}
		defer z.Close()
		names := map[string]*zip.File{}
		for _, entry := range z.File {
			names[entry.Name] = entry
		}
		var wanted []string
		if extension == ".docx" {
			mime = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
			wanted = []string{"word/document.xml"}
		} else {
			mime = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
			if names["xl/sharedStrings.xml"] != nil {
				wanted = append(wanted, "xl/sharedStrings.xml")
			}
			var sheets []string
			for name := range names {
				if strings.HasPrefix(name, "xl/worksheets/sheet") && strings.HasSuffix(name, ".xml") {
					sheets = append(sheets, name)
				}
			}
			sort.Strings(sheets)
			wanted = append(wanted, sheets...)
		}
		if len(wanted) > 128 {
			return "", "", fmt.Errorf("工作表过多，请拆分文档")
		}
		var out strings.Builder
		shared := []string{}
		var total uint64
		for _, part := range wanted {
			entry := names[part]
			if entry == nil {
				continue
			}
			if entry.UncompressedSize64 > (16<<20)-total {
				return "", "", fmt.Errorf("文档展开后过大")
			}
			total += entry.UncompressedSize64
			if total > 16<<20 {
				return "", "", fmt.Errorf("文档展开后过大")
			}
			reader, err := entry.Open()
			if err != nil {
				return "", "", err
			}
			parser := xml.NewDecoder(io.LimitReader(reader, 16<<20))
			cellType := ""
			var item strings.Builder
			for {
				token, err := parser.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					reader.Close()
					return "", "", fmt.Errorf("文档内容损坏")
				}
				switch token := token.(type) {
				case xml.StartElement:
					if token.Name.Local == "c" {
						cellType = ""
						for _, a := range token.Attr {
							if a.Name.Local == "t" {
								cellType = a.Value
							}
						}
					}
					if token.Name.Local == "t" || token.Name.Local == "v" {
						var value string
						if err := parser.DecodeElement(&value, &token); err != nil {
							reader.Close()
							return "", "", err
						}
						if part == "xl/sharedStrings.xml" {
							item.WriteString(value)
						} else {
							if token.Name.Local == "v" && cellType == "s" {
								var i int
								if _, e := fmt.Sscanf(value, "%d", &i); e == nil && i >= 0 && i < len(shared) {
									value = shared[i]
								}
							}
							out.WriteString(value)
							if extension == ".xlsx" {
								out.WriteString("\t")
							}
						}
					}
				case xml.EndElement:
					if part == "xl/sharedStrings.xml" && token.Name.Local == "si" {
						shared = append(shared, item.String())
						item.Reset()
					}
					if token.Name.Local == "p" || token.Name.Local == "row" {
						out.WriteString("\n")
					}
				}
				if out.Len() > mobileTextLimit*4 {
					reader.Close()
					return "", "", fmt.Errorf("文字过多，请拆分文档")
				}
			}
			reader.Close()
		}
		text = out.String()
	case ".txt", ".md", ".csv", ".json", ".xml", ".html", ".log", ".kt", ".go", ".py", ".js", ".ts", ".java", ".yaml", ".yml":
		input, err := os.Open(path)
		if err != nil {
			return "", "", err
		}
		defer input.Close()
		data, err := io.ReadAll(io.LimitReader(input, mobileTextLimit*4+1))
		if len(data) > mobileTextLimit*4 {
			return "", "", fmt.Errorf("文字过多，请拆分文档")
		}
		if err != nil {
			return "", "", err
		}
		if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			return "", "", fmt.Errorf("文本需要 UTF-8 编码")
		}
		mime = "text/plain; charset=utf-8"
		text = string(data)
	default:
		return "", "", fmt.Errorf("暂不支持这种文件，请选择 PDF、Word、Excel 或 UTF-8 文本")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "", fmt.Errorf("未提取到文字；扫描件请发送图片")
	}
	if len([]rune(text)) > mobileTextLimit {
		return "", "", fmt.Errorf("文字超过 64000 字，请拆分文档")
	}
	return text, mime, nil
}

func (m *mobileAPI) uploadFiles(r *http.Request, s *mobileSession) (files []mobileFile, err error) {
	headers := r.MultipartForm.File["files"]
	if len(headers) > 4 {
		return nil, fmt.Errorf("最多添加 4 个文档")
	}
	defer func() {
		if err != nil {
			m.removeSessionFiles(s, files)
		}
	}()
	for _, header := range headers {
		name := filepath.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
		if len([]rune(name)) > 150 || header.Size > mobileFileLimit {
			return files, fmt.Errorf("单个文档不能超过 8 MB")
		}
		input, e := header.Open()
		if e != nil {
			return files, e
		}
		file, e := m.storeDocument(r.Context(), input, name)
		input.Close()
		if e != nil {
			return files, e
		}
		if s.Temporary {
			data, e := os.ReadFile(filepath.Join(m.dir, "file-"+file.ID))
			text, e2 := os.ReadFile(filepath.Join(m.dir, "file-"+file.ID+".txt"))
			m.removeFiles([]mobileFile{file})
			if e != nil || e2 != nil {
				return files, fmt.Errorf("读取文档失败")
			}
			if err := m.storeTemporary(s, "file-"+file.ID, data); err != nil {
				return files, err
			}
			if err := m.storeTemporary(s, "file-"+file.ID+".txt", text); err != nil {
				m.removeSessionFiles(s, []mobileFile{file})
				return files, err
			}
		}
		files = append(files, file)
	}
	return files, nil
}
func (m *mobileAPI) storeDocument(ctx context.Context, input multipart.File, name string) (mobileFile, error) {
	id := randomToken(16)
	path := filepath.Join(m.dir, "file-"+id)
	output, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return mobileFile{}, err
	}
	count, err := io.Copy(output, io.LimitReader(input, mobileFileLimit+1))
	output.Close()
	complete := false
	defer func() {
		if !complete {
			os.Remove(path)
			os.Remove(path + ".txt")
		}
	}()
	if err != nil || count > mobileFileLimit {
		return mobileFile{}, fmt.Errorf("文档过大或上传失败")
	}
	text, mime, err := documentText(ctx, path, name)
	if err != nil {
		return mobileFile{}, err
	}
	if err = os.WriteFile(path+".txt", []byte(text), 0600); err != nil {
		return mobileFile{}, err
	}
	complete = true
	return mobileFile{ID: id, Name: name, MIME: mime, Bytes: count, URL: "/mobile/v1/files/" + id}, nil
}
func (m *mobileAPI) removeFiles(files []mobileFile) {
	for _, f := range files {
		os.Remove(filepath.Join(m.dir, "file-"+f.ID))
		os.Remove(filepath.Join(m.dir, "file-"+f.ID+".txt"))
	}
}
func (m *mobileAPI) serveFile(w http.ResponseWriter, r *http.Request, device, id string) {
	m.mu.Lock()
	var found *mobileFile
	var owner *mobileSession
	for _, s := range m.sessions {
		if s.Device != device {
			continue
		}
		messages := append([]mobileMessage{}, s.Messages...)
		if s.Draft != nil {
			messages = append(messages, *s.Draft)
		}
		for _, msg := range messages {
			for _, f := range msg.Files {
				if f.ID == id {
					value := f
					found = &value
					owner = s
				}
			}
		}
	}
	m.mu.Unlock()
	if found == nil {
		mobileError(w, 404, "文档不存在")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.Query().Get("preview") == "text" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		data, e := m.readDocument(owner, *found, true)
		if e != nil {
			mobileError(w, 404, "文档不存在")
			return
		}
		_, _ = w.Write(data)
		return
	}
	w.Header().Set("Content-Type", found.MIME)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(found.Name)))
	data, e := m.readDocument(owner, *found, false)
	if e != nil {
		mobileError(w, 404, "文档不存在")
		return
	}
	_, _ = w.Write(data)
}

var mobileDocumentLink = regexp.MustCompile(`\[[^\]]+\]\(([^\s)]+)\)`)

func (m *mobileAPI) publishResultFiles(ctx context.Context, sid, text string) (string, []mobileFile) {
	files := []mobileFile{}
	seen := map[string]mobileFile{}
	safeID := strings.Trim(regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(sid, "_"), "._-")
	if len(safeID) > 80 {
		safeID = safeID[:80]
	}
	output := mobileDocumentLink.ReplaceAllStringFunc(text, func(link string) string {
		if len(files) >= 4 {
			return link
		}
		match := mobileDocumentLink.FindStringSubmatch(link)
		path := strings.Trim(match[1], "<>")
		if strings.HasPrefix(path, "file://") {
			parsed, err := url.Parse(path)
			if err != nil || parsed.Host != "" {
				return link
			}
			path = parsed.Path
		}
		if !filepath.IsAbs(path) {
			return link
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return link
		}
		allowed := false
		for _, base := range []string{"/tmp", os.TempDir(), m.server.cfg.DataDir} {
			if base == "" {
				continue
			}
			root, err := filepath.EvalSymlinks(filepath.Join(base, "xiaoli-artifacts", safeID))
			if err != nil {
				continue
			}
			relative, err := filepath.Rel(root, resolved)
			if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				allowed = true
				break
			}
		}
		if !allowed {
			return link
		}
		if existing, ok := seen[resolved]; ok {
			return strings.Replace(link, match[1], existing.URL, 1)
		}
		input, err := os.Open(resolved)
		if err != nil {
			return link
		}
		defer input.Close()
		info, err := input.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > mobileFileLimit {
			return link
		}
		file, err := m.storeDocument(ctx, input, filepath.Base(resolved))
		if err != nil {
			return link
		}
		files = append(files, file)
		seen[resolved] = file
		return strings.Replace(link, match[1], file.URL, 1)
	})
	return output, files
}
