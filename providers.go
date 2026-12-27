package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

func parseProvider(kind string, data []byte) ([]rawItem, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "rss", "atom":
		return parseFeed(data)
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
