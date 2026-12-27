package main

import (
	"encoding/json"
	"bytes"
	"fmt"
	"strings"
)

func parseProvider(kind string, data []byte) ([]rawItem, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "auto":
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
		if len(trimmed) > 0 && trimmed[0] == '{' {
			return parseProvider("json_feed", trimmed)
		}
		return parseFeed(trimmed)
	case "rss", "atom":
		return parseFeed(data)
	case "json_feed":
		var response struct {
			Items []struct {
				ID string `json:"id"`
				Title string `json:"title"`
				URL string `json:"url"`
				ExternalURL string `json:"external_url"`
				ContentText string `json:"content_text"`
				ContentHTML string `json:"content_html"`
				Summary string `json:"summary"`
				Published string `json:"date_published"`
			} `json:"items"`
		}
		if err := json.Unmarshal(data, &response); err != nil { return nil, err }
		if response.Items == nil { return nil, fmt.Errorf("missing items array") }
		items := make([]rawItem, 0, len(response.Items))
		for _, j := range response.Items {
			if j.ID == "" { continue }
			link := j.URL
			if link == "" { link = j.ExternalURL }
			description := j.Summary
			if description == "" { description = j.ContentText }
			if description == "" { description = j.ContentHTML }
			items = append(items, rawItem{Title:j.Title, Link:link, GUID:j.ID, Description:description, Published:j.Published})
		}
		return items, nil
	case "github_releases":
		var releases []struct {
			ID json.Number `json:"id"`
			Name string `json:"name"`
			Tag string `json:"tag_name"`
			URL string `json:"html_url"`
			Body string `json:"body"`
			Published string `json:"published_at"`
			Draft bool `json:"draft"`
		}
		if err := json.Unmarshal(data, &releases); err != nil { return nil, err }
		if releases == nil { return nil, fmt.Errorf("missing releases array") }
		items := make([]rawItem, 0, len(releases))
		for _, j := range releases {
			if j.Draft || j.ID == "" || j.URL == "" { continue }
			title := j.Name
			if title == "" { title = j.Tag }
			items = append(items, rawItem{Title:title, Link:j.URL, GUID:j.ID.String(), Description:j.Body, Published:j.Published})
		}
		return items, nil
	case "hn_algolia":
		var response struct {
			Hits []struct {
				Title string `json:"title"`
				URL string `json:"url"`
				ID string `json:"objectID"`
				Created string `json:"created_at"`
			} `json:"hits"`
		}
		if err := json.Unmarshal(data, &response); err != nil { return nil, err }
		if response.Hits == nil { return nil, fmt.Errorf("missing hits array") }
		items := make([]rawItem, 0, len(response.Hits))
		for _, h := range response.Hits {
			if h.ID == "" || h.Title == "" { continue }
			link := h.URL
			if link == "" { link = "https://news.ycombinator.com/item?id=" + h.ID }
			items = append(items, rawItem{Title:h.Title, Link:link, GUID:h.ID, Published:h.Created})
		}
		return items, nil
	case "remotive":
		var response struct {
			Jobs []struct {
				ID json.Number `json:"id"`
				Title string `json:"title"`
				URL string `json:"url"`
				Description string `json:"description"`
				Published string `json:"publication_date"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(data, &response); err != nil { return nil, err }
		if response.Jobs == nil { return nil, fmt.Errorf("missing jobs array") }
		items := make([]rawItem, 0, len(response.Jobs))
		for _, j := range response.Jobs {
			if j.ID == "" || j.Title == "" || j.URL == "" { continue }
			items = append(items, rawItem{Title:j.Title, Link:j.URL, GUID:j.ID.String(), Description:j.Description, Published:j.Published})
		}
		return items, nil
	default:
		return nil, fmt.Errorf("unsupported provider %q", kind)
	}
}
