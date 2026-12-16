// Command viewer serves a local web page for browsing the channel database:
// channels and their progress, each channel's videos, transcripts as
// paragraphs that link to their moment on YouTube, and a search across all
// transcripts. It only reads; it is safe to run while chug is writing.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/paulstuart/yt-transcript/channels"
)

//go:embed templates.html
var templateFS embed.FS

func main() {
	var dbPath, addr string
	flag.StringVar(&dbPath, "db", "channels.db", "path to SQLite database")
	flag.StringVar(&addr, "addr", "127.0.0.1:8080", "address to serve on")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: viewer [flags]\n\n")
		fmt.Fprintf(os.Stderr, "Serves a page for browsing the channel database, then open the URL it prints.\n\n")
		fmt.Fprintf(os.Stderr, "Flags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if _, err := os.Stat(dbPath); err != nil {
		log.Fatalf("database %s: %v (run from the folder holding it, or pass -db)", dbPath, err)
	}
	repo, err := channels.NewSQLiteRepo(dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer repo.Close()

	h, err := newServer(repo)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()

	fmt.Printf("viewer: http://%s/  (%s; Ctrl-C to stop)\n", addr, dbPath)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

type server struct {
	repo *channels.SQLiteRepo
	tmpl *template.Template
}

func newServer(repo *channels.SQLiteRepo) (http.Handler, error) {
	tmpl, err := template.New("").Funcs(funcs).ParseFS(templateFS, "templates.html")
	if err != nil {
		return nil, err
	}
	s := &server{repo: repo, tmpl: tmpl}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /channel/{id}", s.handleChannel)
	mux.HandleFunc("GET /video/{id}", s.handleVideo)
	mux.HandleFunc("GET /search", s.handleSearch)
	return mux, nil
}

func (s *server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func (s *server) fail(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, err.Error(), http.StatusInternalServerError)
}
