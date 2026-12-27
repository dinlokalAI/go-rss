package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const rssFixture = `<?xml version="1.0"?><rss version="2.0"><channel>
<item><title>Äldre, "post"</title><link>https://x.test/old</link><description>rad ett&#10;rad två</description><guid>old</guid><pubDate>Mon, 01 Jan 2024 09:00:00 +0000</pubDate></item>
<item><title>Ny</title><link>https://x.test/new</link><guid>new</guid><pubDate>Tue, 02 Jan 2024 10:00:00 GMT</pubDate></item>
</channel></rss>`

const atomFixture = `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom">
<entry><title>Atompost</title><id>atom-1</id><updated>2024-01-03T12:30:00+01:00</updated><link rel="alternate" href="https://x.test/atom"/><summary>Atomtext</summary></entry>
</feed>`

func TestExampleConfigCreationPreservesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	if err := createExampleConfig(path); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err != nil {
		t.Fatalf("created invalid config: %v", err)
	}
	original, _ := os.ReadFile(path)
	if err := createExampleConfig(path); err == nil {
		t.Fatal("expected existing-file error")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(original) {
		t.Fatal("existing config changed")
	}
}

func TestConfigStrictValidationAndDefaults(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`{"feeds":[],"unknown":true}`), 0o644)
	if _, err := loadConfig(bad); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("got %v", err)
	}

	valid := filepath.Join(dir, "valid.json")
	writeTestConfig(t, valid, Config{Feeds: []FeedConfig{{Name: " x ", URL: "https://example.test/feed", Enabled: true}}})
	config, err := loadConfig(valid)
	if err != nil {
		t.Fatal(err)
	}
	if config.UserAgent != defaultUserAgent || config.TimeoutSeconds != defaultTimeout || config.Feeds[0].Name != "x" {
		t.Fatalf("bad defaults: %#v", config)
	}
	if newHTTPClient(config).Timeout != 20*time.Second {
		t.Fatal("configured timeout not used")
	}

	for name, feeds := range map[string][]FeedConfig{
		"duplicate": {{Name: "same", URL: "https://a.test", Enabled: true}, {Name: "same", URL: "https://b.test", Enabled: true}},
		"bad-url":   {{Name: "bad", URL: "/relative", Enabled: true}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			writeTestConfig(t, path, Config{Feeds: feeds})
			if _, err := loadConfig(path); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestRSSAtomLimitTagsUserAgentAndDisabled(t *testing.T) {
	var disabled atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "test-agent" {
			t.Errorf("agent=%q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/rss":
			io.WriteString(w, rssFixture)
		case "/atom":
			io.WriteString(w, atomFixture)
		case "/off":
			disabled.Add(1)
		}
	}))
	defer server.Close()
	config := Config{UserAgent: "test-agent", TimeoutSeconds: 2, Feeds: []FeedConfig{
		{Name: "RSS", URL: server.URL + "/rss", Tags: []string{" Go ", "TECH", "go", ""}, Limit: 1, Enabled: true},
		{Name: "atom", URL: server.URL + "/atom", Enabled: true},
		{Name: "off", URL: server.URL + "/off", Enabled: false},
	}}
	items, errs := aggregate(context.Background(), newHTTPClient(config), config)
	if len(errs) != 0 || len(items) != 2 || disabled.Load() != 0 {
		t.Fatalf("items=%d errors=%v disabled=%d", len(items), errs, disabled.Load())
	}
	if items[0].GUID != "atom-1" || items[0].Published != "2024-01-03T11:30:00Z" {
		t.Fatalf("bad Atom item: %#v", items[0])
	}
	if items[1].GUID != "old" || !reflect.DeepEqual(items[1].Tags, []string{"go", "rss", "tech"}) {
		t.Fatalf("bad RSS item: %#v", items[1])
	}
}

func TestPartialFailuresAndResponseLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good":
			io.WriteString(w, atomFixture)
		case "/status":
			http.Error(w, "no", http.StatusBadGateway)
		case "/large":
			io.WriteString(w, strings.Repeat("x", maxResponseBytes+1))
		}
	}))
	defer server.Close()
	config := Config{UserAgent: "test", Feeds: []FeedConfig{
		{Name: "bad-status", URL: server.URL + "/status", Enabled: true},
		{Name: "good", URL: server.URL + "/good", Enabled: true},
		{Name: "large", URL: server.URL + "/large", Enabled: true},
	}}
	items, errs := aggregate(context.Background(), server.Client(), config)
	if len(items) != 1 || len(errs) != 2 {
		t.Fatalf("items=%d errors=%v", len(items), errs)
	}
	if !strings.Contains(errs[0].Error(), "bad-status") || !strings.Contains(errs[1].Error(), "exceeds") {
		t.Fatalf("weak errors: %v", errs)
	}
}

func TestStableIDAndDeterministicSort(t *testing.T) {
	parts := []string{"source", "guid", "link", "2024-01-01T00:00:00Z"}
	base := stableID(parts[0], parts[1], parts[2], parts[3])
	if len(base) != 16 || base != stableID(parts[0], parts[1], parts[2], parts[3]) {
		t.Fatalf("unstable ID %q", base)
	}
	for i := range parts {
		changed := append([]string(nil), parts...)
		changed[i] += "x"
		if stableID(changed[0], changed[1], changed[2], changed[3]) == base {
			t.Fatalf("part %d ignored", i)
		}
	}
	items := deduplicateAndSort([]Item{
		{ID: "b"}, {ID: "c", Published: "2024-01-01T00:00:00Z", Title: "keep"},
		{ID: "a", Published: "2024-01-02T00:00:00Z"}, {ID: "c", Published: "2024-01-01T00:00:00Z", Title: "drop"},
	})
	if got := []string{items[0].ID, items[1].ID, items[2].ID}; !reflect.DeepEqual(got, []string{"a", "c", "b"}) || items[1].Title != "keep" {
		t.Fatalf("bad result: %#v", items)
	}
}

func TestJSONCSVParityAndAtomicFailure(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "items.json")
	csvPath := filepath.Join(dir, "items.csv")
	items := []Item{{ID: "0123456789abcdef", Title: "Svenska ä, \"citat\"", Description: "rad ett\nrad två", Link: "https://x", GUID: "g", FeedName: "f", SourceURL: "https://feed", Tags: []string{"a", "ö"}, FetchedAt: "2024-01-01T00:00:00Z"}}
	if err := writeJSON(jsonPath, items); err != nil {
		t.Fatal(err)
	}
	if err := writeCSV(csvPath, items); err != nil {
		t.Fatal(err)
	}
	var decoded []Item
	data, _ := os.ReadFile(jsonPath)
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	file, _ := os.Open(csvPath)
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[1][0] != decoded[0].ID || records[1][1] != items[0].Title || records[1][3] != items[0].Description || records[1][8] != "a;ö" {
		t.Fatalf("CSV mismatch: %#v", records)
	}

	target := filepath.Join(dir, "target")
	os.WriteFile(target, []byte("original"), 0o644)
	wanted := errors.New("simulated crash")
	if err := atomicWrite(target, func(w io.Writer) error { io.WriteString(w, "partial"); return wanted }); !errors.Is(err, wanted) {
		t.Fatalf("got %v", err)
	}
	after, _ := os.ReadFile(target)
	if string(after) != "original" {
		t.Fatalf("target=%q", after)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".rssagg-*"))
	if len(matches) != 0 {
		t.Fatalf("temp remains: %v", matches)
	}
}

func TestRunExitStatesAndNoMisleadingOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/good" {
			io.WriteString(w, atomFixture)
			return
		}
		http.Error(w, "broken", 500)
	}))
	defer server.Close()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	out := filepath.Join(dir, "items.json")
	writeTestConfig(t, configPath, Config{UserAgent: "test", TimeoutSeconds: 2, Feeds: []FeedConfig{{Name: "good", URL: server.URL + "/good", Enabled: true}, {Name: "bad", URL: server.URL + "/bad", Enabled: true}}})
	var stderr strings.Builder
	if code := run([]string{"-config", configPath, "-out", out}, io.Discard, &stderr); code != 2 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(out); err != nil || !strings.Contains(stderr.String(), `feed "bad"`) {
		t.Fatalf("stat=%v stderr=%s", err, stderr.String())
	}

	badConfig := filepath.Join(dir, "invalid.json")
	os.WriteFile(badConfig, []byte("{"), 0o644)
	badOut := filepath.Join(dir, "bad-output")
	if code := run([]string{"-config", badConfig, "-out", badOut}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("code=%d", code)
	}
	if _, err := os.Stat(badOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected output: %v", err)
	}
}

func TestPathsFollowExecutableUnlessExplicit(t *testing.T) {
	if code := run([]string{"-h"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("help exit code=%d", code)
	}
	opts, err := parseFlags(nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	executable, _ := os.Executable()
	if filepath.Dir(opts.configPath) != filepath.Dir(executable) || filepath.Dir(opts.outPath) != filepath.Dir(executable) {
		t.Fatalf("bad defaults: %#v", opts)
	}
	custom, err := parseFlags([]string{"-config", "relative/config.json", "-out", "relative/items.json"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if custom.configPath != "relative/config.json" || custom.outPath != "relative/items.json" || !custom.configIsUser {
		t.Fatalf("changed explicit paths: %#v", custom)
	}
}

func writeTestConfig(t *testing.T, path string, config Config) {
	t.Helper()
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
