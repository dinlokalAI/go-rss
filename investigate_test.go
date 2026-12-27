//go:build sqlite_fts5

package main

import (
	"path/filepath"
	"testing"
)

func TestInvestigate(t *testing.T) {
	db, e := openStore(filepath.Join(t.TempDir(), "d.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	p := Profile{"Test", map[string][]string{"Stad": {"exempelstad"}}, 2}
	a := Item{Title: "Exempelstad", Link: "https://a.example/a"}
	b := Item{Title: "Exempelstad", Link: "https://b.example/b"}
	if _, e := ingest(db, []Item{b, {}}); e == nil {
		t.Fatal("expected rollback")
	}
	if n, e := ingest(db, []Item{a, b, {Title: "Exempelstad", Link: a.Link + "?utm_source=x#s"}}); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	if n, e := ingest(db, []Item{a}); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	r, e := analyze(db, p, "Exempelstad")
	if e != nil || len(r.Items) != 2 || !r.Signals[0].ThresholdMet {
		t.Fatal(r, e)
	}
	r, e = analyze(db, p, "annan")
	if e != nil || len(r.Items) != 0 {
		t.Fatal(r, e)
	}
}
