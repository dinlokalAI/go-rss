# Go RSS

En lokal RSS/Atom-insamlare och sökbar tipsradar, skriven i Go. Den här publika exempelversionen innehåller endast neutrala profiler, tre allmänna RSS/Atom-källor och fiktiva demoposter.

- Hämtar RSS/Atom och exporterar JSON eller CSV.
- Sparar poster lokalt i SQLite med FTS5-sökning.
- Visar nyheter och ämnessignaler i ett lokalt webbgränssnitt.
- Ingen AI-tjänst, API-nyckel eller server i molnet behövs.

## Bygg och kör

Kräver Go 1.22+, GCC och CGO. Go hämtar SQLite-drivrutinen vid första bygget.

```sh
go test -tags sqlite_fts5 ./...
go build -tags sqlite_fts5 -o radar .
./start.sh demo
```

Öppna http://127.0.0.1:8788. Demots tre poster är fiktiva och kräver ingen nätanslutning. Stäng servern med Ctrl+C.

### Hämta nyheter

```sh
./start.sh hamta
./start.sh visa
```

Direkt export:

```sh
./radar -config config.json -out items.json -csv items.csv
```

Direkt RSS-export returnerar 0 vid framgång, 2 vid delvis hämtning och 1 vid fel. Importera inte tidigare export som ny när hämtningen misslyckats. Undersökningsläget skriver källfel till stderr.

## Anpassning

- [Exempelkällor och tips](sources/TIPS.md)
- [OPML för RSS-läsare](sources/examples.opml)
- [RSS-konfiguration](config.json) – namn, URL, taggar, gräns, aktivering.
- [Ämnesprofil](profil.json) – sökord och gräns för ämnessignaler.

Lägg bara till källor du litar på. Flödesinnehåll är extern, obetrodd data. Källornas tillgänglighet har inte liveverifierats. Ämnessignaler och olika länkdomäner betyder inte oberoende faktabekräftelse. Kontrollera original och villkor innan vidarepublicering.

Go-testfallen använder lokala fixtures. Kompilering och körning av tester behöver verifieras i en miljö med Go-kompilator.
