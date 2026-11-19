package runtime

import "testing"

func TestToolSourcesRequireRealSafeOutput(t *testing.T) {
	if got := toolSources("websearch", "", `{"results":[{"title":"官方","url":"https://example.org/doc"},{"title":"私有","url":"https://example.org/?access_token=secret"}]}`); len(got) != 1 || got[0]["title"] != "官方" {
		t.Fatal(got)
	}
	if got := toolSources("websearch", "", `{"error":"failed","results":[{"url":"https://example.org/"}]}`); len(got) != 0 {
		t.Fatal("failed search became evidence")
	}
	if got := toolSources("unknown", "", `{"url":"https://example.org/"}`); len(got) != 0 {
		t.Fatal("non-search text became sources")
	}
}
