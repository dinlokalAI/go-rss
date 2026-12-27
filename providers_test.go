package main

import "testing"

func TestJSONProviders(t *testing.T) {
	tests := []struct { kind, body, link string }{
		{"hn_algolia", `{"hits":[{"title":"Test","objectID":"123","created_at":"2026-01-01T00:00:00Z"}]}`, "https://news.ycombinator.com/item?id=123"},
		{"remotive", `{"jobs":[{"id":123,"title":"Test","url":"https://example.com/job","publication_date":"2026-01-01T00:00:00"}]}`, "https://example.com/job"},
	}
	for _, tt := range tests {
		items, err := parseProvider(tt.kind, []byte(tt.body))
		if err != nil || len(items) != 1 || items[0].Link != tt.link || items[0].GUID != "123" { t.Fatalf("%s: %v %v", tt.kind, items, err) }
		if _, err := parseProvider(tt.kind, []byte("{}")); err == nil { t.Fatalf("%s: expected missing array error", tt.kind) }
	}
}
