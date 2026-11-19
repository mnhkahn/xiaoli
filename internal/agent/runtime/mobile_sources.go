package runtime

import (
	"encoding/json"
	"net/url"
	"strings"
)

// Only successful search/fetch outputs can produce source chips. Model text is
// not treated as evidence that a source was actually consulted.
func toolSources(name, args, result string) []map[string]string {
	sources := []map[string]string{}
	add := func(title, raw string) {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || len(raw) > 2000 {
			return
		}
		for key := range parsed.Query() {
			key = strings.ToLower(key)
			if strings.Contains(key, "token") || strings.Contains(key, "key") || strings.Contains(key, "signature") || key == "code" {
				return
			}
		}
		if len([]rune(title)) > 200 {
			title = string([]rune(title)[:200])
		}
		sources = append(sources, map[string]string{"title": title, "url": raw})
	}
	switch name {
	case "websearch":
		var data struct {
			Error   string `json:"error"`
			Results []struct {
				Title string `json:"title"`
				URL   string `json:"url"`
			} `json:"results"`
		}
		if json.Unmarshal([]byte(result), &data) == nil && data.Error == "" {
			for _, item := range data.Results {
				if len(sources) >= 10 {
					break
				}
				add(item.Title, item.URL)
			}
		}
	case "webfetch":
		var data struct {
			URL string `json:"url"`
		}
		if json.Unmarshal([]byte(args), &data) == nil {
			add(data.URL, data.URL)
		}
	}
	return sources
}
