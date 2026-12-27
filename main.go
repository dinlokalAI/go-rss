package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	version          = "0.1.0"
	defaultUserAgent = "rssagg/0.1 (+local)"
	defaultTimeout   = 20
	maxTimeout       = 300
	maxResponseBytes = 10 << 20
)

type Config struct {
	UserAgent      string       `json:"user_agent"`
	TimeoutSeconds int          `json:"timeout_seconds"`
	Feeds          []FeedConfig `json:"feeds"`
}

type FeedConfig struct {
	Name    string   `json:"name"`
	Type    string   `json:"type,omitempty"`
	URL     string   `json:"url"`
	Tags    []string `json:"tags"`
	Limit   int      `json:"limit"`
	Enabled bool     `json:"enabled"`
}

type Item struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Link        string   `json:"link"`
	Description string   `json:"description"`
	Published   string   `json:"published"`
	GUID        string   `json:"guid"`
	FeedName    string   `json:"feed_name"`
	SourceURL   string   `json:"source_url"`
	Tags        []string `json:"tags"`
	FetchedAt   string   `json:"fetched_at"`
}

type rawItem struct {
	Title       string
	Link        string
	Description string
	Published   string
	GUID        string
}

type trackedString struct {
	value string
	set   bool
}

func (s *trackedString) String() string { return s.value }
func (s *trackedString) Set(value string) error {
	s.value = value
	s.set = true
	return nil
}

type cliOptions struct {
	configPath   string
	outPath      string
	csvPath      string
	configIsUser bool
	verbose      bool
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "investigate" {
		if err := investigate(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	opts, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "command line: %v\n", err)
		return 1
	}
	if opts.verbose {
		fmt.Fprintf(stderr, "rssagg %s\nconfig: %s\njson: %s\n", version, opts.configPath, opts.outPath)
		if opts.csvPath != "" {
			fmt.Fprintf(stderr, "csv: %s\n", opts.csvPath)
		}
	}

	config, err := loadConfig(opts.configPath)
	if errors.Is(err, os.ErrNotExist) && !opts.configIsUser {
		if createErr := createExampleConfig(opts.configPath); createErr != nil {
			fmt.Fprintf(stderr, "create example config %q: %v\n", opts.configPath, createErr)
			return 1
		}
		fmt.Fprintf(stdout, "Created example configuration at %s. Edit it, then run rssagg again.\n", opts.configPath)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "load config %q: %v\n", opts.configPath, err)
		return 1
	}

	client := newHTTPClient(config)
	items, feedErrors := aggregate(context.Background(), client, config)
	for _, feedErr := range feedErrors {
		fmt.Fprintln(stderr, feedErr)
	}
	if len(items) == 0 {
		fmt.Fprintln(stderr, "no enabled feed produced any items; output was not written")
		return 1
	}
	if err := writeJSON(opts.outPath, items); err != nil {
		fmt.Fprintf(stderr, "write JSON %q: %v\n", opts.outPath, err)
		return 1
	}
	if opts.csvPath != "" {
		if err := writeCSV(opts.csvPath, items); err != nil {
			fmt.Fprintf(stderr, "write CSV %q: %v\n", opts.csvPath, err)
			return 1
		}
	}

	fmt.Fprintf(stdout, "Wrote %d items to %s\n", len(items), opts.outPath)
	if len(feedErrors) > 0 {
		return 2
	}
	return 0
}

func newHTTPClient(config Config) *http.Client {
	return &http.Client{Timeout: time.Duration(config.TimeoutSeconds) * time.Second}
}

func parseFlags(args []string, stderr io.Writer) (cliOptions, error) {
	executable, err := os.Executable()
	if err != nil {
		return cliOptions{}, fmt.Errorf("locate executable: %w", err)
	}
	baseDir := filepath.Dir(executable)
	configFlag := trackedString{value: filepath.Join(baseDir, "config.json")}
	outFlag := trackedString{value: filepath.Join(baseDir, "items.json")}
	csvFlag := trackedString{}
	flags := flag.NewFlagSet("rssagg", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Var(&configFlag, "config", "path to JSON configuration")
	flags.Var(&outFlag, "out", "path to JSON output")
	flags.Var(&csvFlag, "csv", "path to CSV output (empty disables CSV)")
	verbose := flags.Bool("v", false, "show version and run information")
	if err := flags.Parse(args); err != nil {
		return cliOptions{}, err
	}
	if flags.NArg() != 0 {
		return cliOptions{}, fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	return cliOptions{
		configPath:   configFlag.value,
		outPath:      outFlag.value,
		csvPath:      csvFlag.value,
		configIsUser: configFlag.set,
		verbose:      *verbose,
	}, nil
}

func loadConfig(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var config Config
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("decode JSON: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, errors.New("decode JSON: multiple top-level values")
		}
		return Config{}, fmt.Errorf("decode JSON: %w", err)
	}
	if err := validateConfig(&config); err != nil {
		return Config{}, err
	}
	return config, nil
}

func validateConfig(config *Config) error {
	config.UserAgent = strings.TrimSpace(config.UserAgent)
	if config.UserAgent == "" {
		config.UserAgent = defaultUserAgent
	}
	if config.TimeoutSeconds <= 0 {
		config.TimeoutSeconds = defaultTimeout
	}
	if config.TimeoutSeconds > maxTimeout {
		return fmt.Errorf("timeout_seconds must not exceed %d", maxTimeout)
	}

	names := make(map[string]struct{})
	for index := range config.Feeds {
		feed := &config.Feeds[index]
		if !feed.Enabled {
			continue
		}
		feed.Name = strings.TrimSpace(feed.Name)
		if feed.Name == "" {
			return fmt.Errorf("feeds[%d].name must not be empty", index)
		}
		if _, exists := names[feed.Name]; exists {
			return fmt.Errorf("enabled feed name %q is not unique", feed.Name)
		}
		names[feed.Name] = struct{}{}
		parsedURL, err := url.Parse(feed.URL)
		if err != nil || parsedURL.IsAbs() == false || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
			return fmt.Errorf("feeds[%d].url must be an absolute HTTP or HTTPS URL", index)
		}
	}
	return nil
}

func aggregate(ctx context.Context, client *http.Client, config Config) ([]Item, []error) {
	var allItems []Item
	var feedErrors []error
	for _, feed := range config.Feeds {
		if !feed.Enabled {
			continue
		}
		items, err := fetchFeed(ctx, client, config.UserAgent, feed)
		if err != nil {
			feedErrors = append(feedErrors, fmt.Errorf("feed %q (%s): %w", feed.Name, feed.URL, err))
			continue
		}
		allItems = append(allItems, items...)
	}
	return deduplicateAndSort(allItems), feedErrors
}

func fetchFeed(ctx context.Context, client *http.Client, userAgent string, feed FeedConfig) ([]Item, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, feed.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("unexpected HTTP status %s", response.Status)
	}

	limited := io.LimitReader(response.Body, maxResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", maxResponseBytes)
	}
	rawItems, err := parseProvider(feed.Type, body)
	if err != nil {
		return nil, err
	}
	if feed.Limit > 0 && len(rawItems) > feed.Limit {
		rawItems = rawItems[:feed.Limit]
	}
	fetchedAt := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	tags := normalizeTags(append(append([]string(nil), feed.Tags...), feed.Name))
	items := make([]Item, 0, len(rawItems))
	for _, raw := range rawItems {
		published := normalizeTime(raw.Published)
		item := Item{
			Title:       strings.TrimSpace(raw.Title),
			Link:        strings.TrimSpace(raw.Link),
			Description: strings.TrimSpace(raw.Description),
			Published:   published,
			GUID:        strings.TrimSpace(raw.GUID),
			FeedName:    feed.Name,
			SourceURL:   feed.URL,
			Tags:        append([]string(nil), tags...),
			FetchedAt:   fetchedAt,
		}
		item.ID = stableID(item.SourceURL, item.GUID, item.Link, item.Published)
		items = append(items, item)
	}
	return items, nil
}

func stableID(sourceURL, guid, link, published string) string {
	hash := sha256.New()
	for index, component := range []string{sourceURL, guid, link, published} {
		if index > 0 {
			hash.Write([]byte{0})
		}
		hash.Write([]byte(component))
	}
	return hex.EncodeToString(hash.Sum(nil))[:16]
}

func normalizeTags(tags []string) []string {
	unique := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag != "" {
			unique[tag] = struct{}{}
		}
	}
	result := make([]string, 0, len(unique))
	for tag := range unique {
		result = append(result, tag)
	}
	sort.Strings(result)
	return result
}

func normalizeTime(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05",
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		"Mon, 2 Jan 2006 15:04:05 MST",
		"Mon, 2 Jan 2006 15:04:05 -0700",
		"2006-01-02 15:04:05 -0700",
	}
	for _, layout := range layouts {
		parsed, err := time.Parse(layout, value)
		if err == nil {
			return parsed.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func deduplicateAndSort(items []Item) []Item {
	seen := make(map[string]struct{}, len(items))
	unique := make([]Item, 0, len(items))
	for _, item := range items {
		if _, exists := seen[item.ID]; exists {
			continue
		}
		seen[item.ID] = struct{}{}
		unique = append(unique, item)
	}
	sort.Slice(unique, func(i, j int) bool {
		left, leftOK := parseNormalizedTime(unique[i].Published)
		right, rightOK := parseNormalizedTime(unique[j].Published)
		if leftOK != rightOK {
			return leftOK
		}
		if leftOK && !left.Equal(right) {
			return left.After(right)
		}
		return unique[i].ID < unique[j].ID
	})
	return unique
}

func parseNormalizedTime(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, value)
	return parsed, err == nil
}

type rssDocument struct {
	Channel struct {
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			GUID        string `xml:"guid"`
			PubDate     string `xml:"pubDate"`
		} `xml:"item"`
	} `xml:"channel"`
}

type atomDocument struct {
	Entries []struct {
		Title     string `xml:"title"`
		ID        string `xml:"id"`
		Published string `xml:"published"`
		Updated   string `xml:"updated"`
		Summary   string `xml:"summary"`
		Content   string `xml:"content"`
		Links     []struct {
			Rel  string `xml:"rel,attr"`
			Href string `xml:"href,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

func parseFeed(data []byte) ([]rawItem, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("parse feed: empty XML document")
		}
		if err != nil {
			return nil, fmt.Errorf("parse feed XML: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch strings.ToLower(start.Name.Local) {
		case "rss":
			var document rssDocument
			if err := decoder.DecodeElement(&document, &start); err != nil {
				return nil, fmt.Errorf("parse RSS: %w", err)
			}
			items := make([]rawItem, 0, len(document.Channel.Items))
			for _, item := range document.Channel.Items {
				items = append(items, rawItem{item.Title, item.Link, item.Description, item.PubDate, item.GUID})
			}
			return items, nil
		case "feed":
			var document atomDocument
			if err := decoder.DecodeElement(&document, &start); err != nil {
				return nil, fmt.Errorf("parse Atom: %w", err)
			}
			items := make([]rawItem, 0, len(document.Entries))
			for _, entry := range document.Entries {
				published := entry.Published
				if strings.TrimSpace(published) == "" {
					published = entry.Updated
				}
				description := entry.Summary
				if strings.TrimSpace(description) == "" {
					description = entry.Content
				}
				items = append(items, rawItem{entry.Title, atomLink(entry.Links), description, published, entry.ID})
			}
			return items, nil
		default:
			return nil, fmt.Errorf("unsupported feed root element %q", start.Name.Local)
		}
	}
}

func atomLink(links []struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}) string {
	for _, link := range links {
		if link.Rel == "alternate" && link.Href != "" {
			return link.Href
		}
	}
	for _, link := range links {
		if (link.Rel == "" || link.Rel == "alternate") && link.Href != "" {
			return link.Href
		}
	}
	return ""
}

func writeJSON(path string, items []Item) error {
	return atomicWrite(path, func(writer io.Writer) error {
		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		return encoder.Encode(items)
	})
}

func writeCSV(path string, items []Item) error {
	return atomicWrite(path, func(writer io.Writer) error {
		csvWriter := csv.NewWriter(writer)
		if err := csvWriter.Write([]string{"id", "title", "link", "description", "published", "guid", "feed_name", "source_url", "tags", "fetched_at"}); err != nil {
			return err
		}
		for _, item := range items {
			record := []string{item.ID, item.Title, item.Link, item.Description, item.Published, item.GUID, item.FeedName, item.SourceURL, strings.Join(item.Tags, ";"), item.FetchedAt}
			if err := csvWriter.Write(record); err != nil {
				return err
			}
		}
		csvWriter.Flush()
		return csvWriter.Error()
	})
}

func atomicWrite(path string, write func(io.Writer) error) (resultErr error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".rssagg-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() {
		temporary.Close()
		if removeErr := os.Remove(temporaryPath); resultErr == nil && removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			resultErr = removeErr
		}
	}()
	if err := temporary.Chmod(0o644); err != nil {
		return err
	}
	if err := write(temporary); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func createExampleConfig(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("configuration appeared during creation and was preserved")
		}
		return err
	}
	config := Config{
		UserAgent:      defaultUserAgent,
		TimeoutSeconds: defaultTimeout,
		Feeds: []FeedConfig{{
			Name: "golang", URL: "https://go.dev/blog/feed.atom", Tags: []string{"go", "programming"}, Limit: 10, Enabled: true,
		}},
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(config); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}
