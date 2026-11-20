package collector

import (
	"fmt"
	"hash/fnv"
	"html"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
)

// Maze serves an endless tree of believable folders and files. Every page is
// generated from the trap token and the path, so the tree is stable between
// visits without being stored, and every page is written slowly.
//
// It only stalls and records. Nothing in it acts on the visitor.
type Maze struct {
	// Delay is the pause between lines of a response. Default 400ms.
	Delay time.Duration
	// MaxSlow caps how many responses are being dripped at once. Past the
	// cap pages are served at full speed, so the maze cannot be used to tie
	// up the server it runs on. Default 64.
	MaxSlow int

	slow chan struct{}
}

// NewMaze returns a maze with the given per-line delay.
func NewMaze(delay time.Duration, maxSlow int) *Maze {
	if maxSlow <= 0 {
		maxSlow = 64
	}
	return &Maze{Delay: delay, MaxSlow: maxSlow, slow: make(chan struct{}, maxSlow)}
}

var (
	mazeDirs  = []string{"backup", "archive", "2023", "2024", "2025", "db", "dumps", "keys", "config", "deploy", "prod", "staging", "secrets", "finance", "hr", "exports", "old", "private", "vault", "customers", "payroll", "terraform", "k8s", "ci", "legal", "invoices", "tmp", "migration"}
	mazeFiles = []string{".env", "credentials.json", "dump.sql", "users.csv", "notes.txt", "config.yaml", "passwords.txt", "api-keys.txt", "inventory.csv", "restore.sh"}
	mazeNames = []string{"Marta Lindqvist", "Daniel Okafor", "Ines Carvalho", "Tomas Novak", "Aiko Tanaka", "Luca Ferri", "Sara Haddad", "Piotr Zielinski"}
)

func mazeRand(tok, rest string) *rand.Rand {
	h := fnv.New64a()
	h.Write([]byte(tok))
	h.Write([]byte{0})
	h.Write([]byte(rest))
	seed := h.Sum64()
	return rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
}

func pick(r *rand.Rand, from []string, n int) []string {
	idx := r.Perm(len(from))
	if n > len(idx) {
		n = len(idx)
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = from[idx[i]]
	}
	return out
}

// Serve writes the maze page for rest, the path below the trap's maze root.
func (m *Maze) Serve(w http.ResponseWriter, r *http.Request, tok, rest string) {
	rng := mazeRand(tok, rest)
	var lines []string
	if rest == "" || strings.HasSuffix(rest, "/") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		lines = mazeListing(rng, "/"+rest)
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		// Credentials in a maze file point back into the maze, relative to
		// wherever it is mounted, so using one is another bite.
		scheme := "https"
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") != "https" {
			scheme = "http"
		}
		root := strings.TrimSuffix(r.URL.Path, rest)
		lines = mazeFile(rng, lastSegment(rest), scheme+"://"+r.Host+root+"api/v1")
	}
	w.Header().Set("Cache-Control", "no-store")

	slow := m.Delay > 0
	if slow {
		select {
		case m.slow <- struct{}{}:
			defer func() { <-m.slow }()
		default:
			slow = false
		}
	}
	rc := http.NewResponseController(w)
	if slow {
		// A dripped page outlives the server's write timeout by design.
		rc.SetWriteDeadline(time.Now().Add(time.Duration(len(lines)+2)*m.Delay + 30*time.Second))
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return
		}
		if !slow {
			continue
		}
		rc.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(m.Delay):
		}
	}
}

func mazeListing(r *rand.Rand, path string) []string {
	title := "Index of " + html.EscapeString(path)
	lines := []string{"<html><head><title>" + title + "</title></head><body>", "<h1>" + title + "</h1><hr><pre>", `<a href="../">../</a>`}
	for _, d := range pick(r, mazeDirs, 4+r.IntN(5)) {
		lines = append(lines, fmt.Sprintf(`<a href="%s/">%s/</a>%s%s       -`, d, d, strings.Repeat(" ", 28-len(d)), mazeDate(r)))
	}
	for _, f := range pick(r, mazeFiles, 2+r.IntN(4)) {
		lines = append(lines, fmt.Sprintf(`<a href="%s">%s</a>%s%s  %6d`, f, f, strings.Repeat(" ", 29-len(f)), mazeDate(r), 400+r.IntN(90000)))
	}
	return append(lines, "</pre><hr></body></html>")
}

func mazeDate(r *rand.Rand) string {
	return fmt.Sprintf("%02d-%s-%d %02d:%02d", 1+r.IntN(28), []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}[r.IntN(12)], 2023+r.IntN(3), r.IntN(24), r.IntN(60))
}

func mazeHex(r *rand.Rand, n int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = digits[r.IntN(16)]
	}
	return string(b)
}

// mazeFile returns fake file content. Credentials in it use api, an address
// inside the maze, so using one is a second bite.
func mazeFile(r *rand.Rand, name, api string) []string {
	next := pick(r, mazeDirs, 2)
	var lines []string
	switch {
	case strings.HasSuffix(name, ".csv"):
		lines = append(lines, "id,name,email,role,last_login")
		for i := 0; i < 18+r.IntN(12); i++ {
			n := mazeNames[r.IntN(len(mazeNames))]
			lines = append(lines, fmt.Sprintf("%d,%s,%s@example.com,%s,%s", 1000+i, n, strings.ToLower(strings.ReplaceAll(n, " ", ".")), []string{"admin", "staff", "billing", "readonly"}[r.IntN(4)], mazeDate(r)))
		}
	case strings.HasSuffix(name, ".sql"):
		lines = append(lines, "-- PostgreSQL database dump", "SET statement_timeout = 0;", "CREATE TABLE accounts (id integer, email text, password_hash text, api_key text);")
		for i := 0; i < 16+r.IntN(10); i++ {
			lines = append(lines, fmt.Sprintf("INSERT INTO accounts VALUES (%d, 'user%d@example.com', '$2b$12$%s', 'ak_%s');", i+1, i+1, mazeHex(r, 40), mazeHex(r, 24)))
		}
	case strings.HasSuffix(name, ".sh"):
		lines = append(lines, "#!/bin/sh", "# restore the nightly backup", "set -e", fmt.Sprintf("curl -sS -H \"Authorization: Bearer %s\" %s/restore", mazeHex(r, 32), api), fmt.Sprintf("tar xzf ../%s/latest.tar.gz", next[0]))
	default:
		lines = append(lines,
			"# production settings, do not commit",
			"API_URL="+api,
			"API_KEY=sk_live_"+mazeHex(r, 32),
			"DB_HOST=db-primary.internal",
			"DB_USER=svc_backup",
			"DB_PASSWORD="+mazeHex(r, 20),
			"S3_BUCKET=corp-backups-"+mazeHex(r, 6),
		)
		for i := 0; i < 8+r.IntN(8); i++ {
			lines = append(lines, fmt.Sprintf("SERVICE_%d_TOKEN=%s", i+1, mazeHex(r, 32)))
		}
	}
	return append(lines, fmt.Sprintf("# older copies: ../%s/ and ../%s/", next[0], next[1]))
}
