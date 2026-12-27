package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

//go:embed desk.html
var desk string

type Profile struct {
	Name       string
	Topics     map[string][]string
	MinSources int
}
type Finding struct {
	Title, Source, Link, Date, Summary string
	Topics                             []string
}
type Signal struct {
	Topic         string
	Sources, Hits int
	ThresholdMet     bool
}
type Report struct {
	Profile string
	Minimum int
	Signals []Signal
	Items   []Finding
}

func openStore(path string) (*sql.DB, error) {
	db, e := sql.Open("sqlite3", path+"?_busy_timeout=5000")
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec(`CREATE TABLE IF NOT EXISTS docs(id INTEGER PRIMARY KEY, uid TEXT UNIQUE,title TEXT,source TEXT,link TEXT,stamp TEXT,body TEXT);
 CREATE VIRTUAL TABLE IF NOT EXISTS idx USING fts5(title,source,body);
 CREATE TRIGGER IF NOT EXISTS addidx AFTER INSERT ON docs BEGIN INSERT INTO idx(rowid,title,source,body) VALUES(new.id,new.title,new.source,new.body); END;`)
	return db, e
}

var markup = regexp.MustCompile("<[^>]*>")

func clean(s string) string {
	return strings.Join(strings.Fields(markup.ReplaceAllString(s, " ")), " ")
}
func ingest(db *sql.DB, items []Item) (int, error) {
	tx, e := db.Begin()
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	n := 0
	for _, a := range items {
		title := clean(a.Title)
		if title == "" {
			return 0, fmt.Errorf("post utan titel")
		}
		link := strings.TrimSpace(a.Link)
		u, e := url.Parse(link)
		src := clean(a.FeedName)
		if e == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" {
			src = strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			u.Fragment = ""
			q := u.Query()
			for k := range q {
				if strings.HasPrefix(k, "utm_") {
					q.Del(k)
				}
			}
			u.RawQuery = q.Encode()
			link = u.String()
		} else {
			link = ""
		}
		key := link
		if key == "" {
			key = src + "|" + title + "|" + a.Published
		}
		d := ""
		if t, ok := parseNormalizedTime(a.Published); ok {
			d = t.UTC().Format(time.RFC3339)
		}
		r, e := tx.Exec("INSERT OR IGNORE INTO docs(uid,title,source,link,stamp,body) VALUES(?,?,?,?,?,?)", fmt.Sprintf("%x", sha256.Sum256([]byte(key))), title, src, link, d, clean(a.Description))
		if e != nil {
			return 0, e
		}
		v, _ := r.RowsAffected()
		n += int(v)
	}
	return n, tx.Commit()
}
func analyze(db *sql.DB, p Profile, q string) (Report, error) {
	out := Report{p.Name, p.MinSources, []Signal{}, []Finding{}}
	sqlq := "SELECT title,source,link,stamp,body FROM docs"
	var params []any
	if strings.TrimSpace(q) != "" {
		sqlq += " WHERE id IN (SELECT rowid FROM idx WHERE idx MATCH ?)"
		params = append(params, `"`+strings.ReplaceAll(q, `"`, `""`)+`"`)
	}
	rows, e := db.Query(sqlq+" ORDER BY stamp DESC,id DESC LIMIT 3000", params...)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	hosts := map[string]map[string]bool{}
	hits := map[string]int{}
	for rows.Next() {
		var a Finding
		if e = rows.Scan(&a.Title, &a.Source, &a.Link, &a.Date, &a.Summary); e != nil {
			return out, e
		}
		s := strings.ToLower(a.Title + " " + a.Summary)
		for topic, terms := range p.Topics {
			for _, term := range terms {
				if term != "" && strings.Contains(s, strings.ToLower(term)) {
					a.Topics = append(a.Topics, topic)
					hits[topic]++
					if hosts[topic] == nil {
						hosts[topic] = map[string]bool{}
					}
					if a.Link != "" {
						hosts[topic][a.Source] = true
					}
					break
				}
			}
		}
		if len(a.Topics) > 0 {
			sort.Strings(a.Topics)
			out.Items = append(out.Items, a)
		}
	}
	for k, n := range hits {
		out.Signals = append(out.Signals, Signal{k, len(hosts[k]), n, len(hosts[k]) >= p.MinSources})
	}
	sort.Slice(out.Signals, func(i, j int) bool {
		a, b := out.Signals[i], out.Signals[j]
		if a.Sources != b.Sources {
			return a.Sources > b.Sources
		}
		return a.Topic < b.Topic
	})
	return out, rows.Err()
}
func investigate(args []string) error {
	f := flag.NewFlagSet("investigate", flag.ContinueOnError)
	profile := f.String("profile", "profil.json", "sökprofil")
	path := f.String("db", "radar.sqlite", "SQLite")
	port := f.Int("port", 0, "lokal webbport")
	query := f.String("q", "", "sökfras")
	feed := f.String("feeds", "", "RSS-konfiguration")
	if e := f.Parse(args); e != nil {
		return e
	}
	var p Profile
	b, e := os.ReadFile(*profile)
	if e != nil {
		return e
	}
	if e = json.Unmarshal(b, &p); e != nil {
		return e
	}
	if len(p.Topics) == 0 || p.MinSources < 1 {
		return fmt.Errorf("ogiltig profil")
	}
	db, e := openStore(*path)
	if e != nil {
		return e
	}
	defer db.Close()
	var items []Item
	for _, file := range f.Args() {
		b, e := os.ReadFile(file)
		if e != nil {
			return e
		}
		var batch []Item
		if e = json.Unmarshal(b, &batch); e != nil {
			return fmt.Errorf("%s: %w", file, e)
		}
		items = append(items, batch...)
	}
	if *feed != "" {
		config, e := loadConfig(*feed)
		if e != nil {
			return e
		}
		batch, errs := aggregate(context.Background(), newHTTPClient(config), config)
		for _, err := range errs {
			fmt.Fprintln(os.Stderr, err)
		}
		if len(batch) == 0 {
			return fmt.Errorf("inga nya RSS-data hämtade")
		}
		items = append(items, batch...)
	}
	if len(items) > 0 {
		n, e := ingest(db, items)
		if e != nil {
			return e
		}
		fmt.Fprintln(os.Stderr, n, "nya poster")
	}
	if *port == 0 {
		r, e := analyze(db, p, *query)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(r)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr && r.Host != strings.Replace(addr, "127.0.0.1", "localhost", 1) {
			http.Error(w, "Host", 403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'none'")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, desk)
		case "/api/report":
			rep, e := analyze(db, p, r.URL.Query().Get("q"))
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(rep)
		default:
			http.NotFound(w, r)
		}
	})
	fmt.Println("http://" + addr)
	return (&http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe()
}
