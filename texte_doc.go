package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Full text of an amended document (proposition, projet, texte de la
// commission…), split into articles and numbered alinéas. The Assemblée
// publishes each document as HTML at /dyn/opendata/<uid>.html; alinéa
// numbers are drawn as images in the margin, so they are rebuilt by
// counting the paragraphs that carry one, article by article.

const defaultDocBase = "https://www.assemblee-nationale.fr/dyn/opendata/"

type DocAlinea struct {
	N     int    `json:"n"`     // alinéa number, 0 = unnumbered note
	Texte string `json:"texte"` // plain text
	Titre bool   `json:"titre"` // a heading quoted in the text (« Chapitre II »)
}

type DocArticle struct {
	Cle     string      `json:"cle"`               // normalised key: "1", "3 bis", "unique"
	Titre   string      `json:"titre"`             // "Article 3 bis (nouveau)"
	Objet   string      `json:"objet,omitempty"`   // subtitle under the number (social security, budget laws)
	Entetes []string    `json:"entetes,omitempty"` // titre / chapitre headings just before
	Alineas []DocAlinea `json:"alineas"`
}

type Doc struct {
	Ref      string       `json:"ref"`
	URL      string       `json:"url"`
	Articles []DocArticle `json:"articles"`
	Fetched  string       `json:"fetched"`
}

var (
	reAnnexe     = regexp.MustCompile(`(?i)^annexe(?:\s+([A-Z0-9]{1,3}))?$`)
	reOrdinalSp  = regexp.MustCompile(`\b(\d+)\s+(er|re|ère|e|nd|nde)\b`)
	reMention    = regexp.MustCompile(`(?i)^\((?:non modifiée?s?|supprimée?s?|conformes?|pour coordination|dispositions? déclarées? .*)\)\.?$`)
	reBr         = regexp.MustCompile(`(?i)<br\s*/?>`)
	reDocPara    = regexp.MustCompile(`(?s)<p class="([^"]+)"[^>]*>(.*?)</p>`)
	reDocRef     = regexp.MustCompile(`^[A-Z]{4,}R5L\d{2}[A-Z0-9-]{2,40}$`)
	reArticleKey = regexp.MustCompile(`(?i)^(?:article\s+)?(premier|1er|liminaire|unique|\d+)(?:\s*(?:er))?(?:\s+(bis|ter|quater|quinquies|sexies|septies|octies|nonies|decies|[a-z]+ies|[A-Z]{1,2}))?\b`)
)

// docText turns a paragraph's inner HTML into plain text.
func docText(inner string) string {
	s := reBr.ReplaceAllString(inner, " ")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return normText(s)
}

// normText unifies the typography of the text and of the dispositifs so
// that quoted fragments can be found: non-breaking spaces and hyphens,
// apostrophes, runs of spaces.
func normText(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', ' ', ' ', '\t', '\n', '\r':
			return ' '
		case '‑', '‐':
			return '-'
		case '\'':
			return '’'
		}
		return r
	}, s)
	s = reOrdinalSp.ReplaceAllString(s, "$1$2") // "1 er" (superscript lost) → "1er"
	return strings.TrimSpace(reWS.ReplaceAllString(s, " "))
}

// ArticleKey normalises "Article 1er", "Article PREMIER", "3 bis (nouveau)"
// into a comparable key ("1", "3 bis"). Empty when not an article.
func ArticleKey(s string) string {
	s = normText(s)
	if m := reAnnexe.FindStringSubmatch(s); m != nil {
		return strings.ToLower(strings.TrimSpace("annexe " + m[1]))
	}
	m := reArticleKey.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	n := strings.ToLower(m[1])
	if n == "premier" || n == "1er" {
		n = "1"
	}
	if m[2] != "" {
		n += " " + strings.ToLower(m[2])
	}
	return n
}

// ParseDocHTML splits the document into articles. Paragraphs before the
// first article (exposé des motifs, title) are dropped.
func ParseDocHTML(page string) []DocArticle {
	var arts []DocArticle
	var heads []string
	var cur *DocArticle
	numbered := 0
	flush := func() {
		if cur == nil {
			return
		}
		// An article without numbered paragraphs has one alinéa per
		// paragraph, numbered in order (a single alinéa is not printed).
		if numbered == 0 {
			n := 0
			for i := range cur.Alineas {
				if reMention.MatchString(cur.Alineas[i].Texte) {
					continue
				}
				n++
				cur.Alineas[i].N = n
			}
		}
		arts = append(arts, *cur)
		cur = nil
	}
	for _, m := range reDocPara.FindAllStringSubmatch(page, -1) {
		cls, inner := m[1], m[2]
		txt := docText(inner)
		switch {
		case strings.Contains(cls, "ArticleNum"):
			flush()
			head, sub, _ := strings.Cut(reBr.ReplaceAllString(inner, "\x00"), "\x00")
			txt = docText(head)
			cur = &DocArticle{Cle: ArticleKey(txt), Titre: txt, Objet: docText(sub), Entetes: heads}
			heads, numbered = nil, 0
			continue
		case strings.Contains(cls, "Footer"), strings.Contains(cls, "Header"):
			continue
		case !strings.Contains(inner, "<img") && reAnnexe.MatchString(txt):
			// annexes (PLFSS report…) are amended like articles
			flush()
			cur = &DocArticle{Cle: ArticleKey(txt), Titre: txt, Entetes: heads}
			heads, numbered = nil, 0
			continue
		}
		hasNum := strings.Contains(inner, "<img")
		isHead := strings.Contains(cls, "Titre") || strings.Contains(cls, "Chapitre") || strings.Contains(cls, "Section") || strings.Contains(cls, "Livre") || strings.Contains(cls, "Partie")
		if cur == nil || (isHead && !hasNum && !strings.HasPrefix(txt, "«")) {
			// Structure headings of the bill itself (TITRE II…) introduce
			// the next article.
			if isHead && txt != "" {
				if cur != nil {
					flush()
				}
				heads = append(heads, txt)
			}
			continue
		}
		if txt == "" {
			continue
		}
		a := DocAlinea{Texte: txt, Titre: isHead}
		if hasNum && !reMention.MatchString(txt) {
			numbered++
			a.N = numbered
		}
		cur.Alineas = append(cur.Alineas, a)
	}
	flush()
	return arts
}

// docFetcher downloads and caches documents (one download per ref at a time).
type docFetcher struct {
	base   string
	client *http.Client
	mu     sync.Mutex
	flight map[string]*sync.Mutex
}

func newDocFetcher(base string) *docFetcher {
	return &docFetcher{base: base, client: &http.Client{Timeout: 90 * time.Second}, flight: map[string]*sync.Mutex{}}
}

var errNoDoc = errors.New("texte non disponible")

// Doc returns the parsed document, from the cache or the Assemblée.
func (s *Store) Doc(ctx context.Context, f *docFetcher, ref string) (*Doc, error) {
	if !reDocRef.MatchString(ref) {
		return nil, fmt.Errorf("référence invalide")
	}
	// load returns the cached document, re-parsed from the stored page when
	// it was split by an older version of the parser.
	load := func() (*Doc, error) {
		var data, fetched string
		var page []byte
		var version int
		err := s.db.QueryRow(`SELECT COALESCE(data,''), COALESCE(fetched,''), html, COALESCE(version,0) FROM od_docs WHERE ref = ?`, ref).Scan(&data, &fetched, &page, &version)
		if err != nil {
			return nil, err
		}
		if version == docParserVersion {
			var d Doc
			if err := json.Unmarshal([]byte(data), &d); err == nil {
				return &d, nil
			}
		}
		raw, err := gunzip(page)
		if err != nil {
			return nil, err
		}
		d := s.storeDoc(ref, fetched, raw)
		return d, nil
	}
	if d, err := load(); err == nil {
		return d, nil
	}
	if f == nil {
		return nil, errNoDoc
	}
	f.mu.Lock()
	l := f.flight[ref]
	if l == nil {
		l = &sync.Mutex{}
		f.flight[ref] = l
	}
	f.mu.Unlock()
	l.Lock()
	defer l.Unlock()
	if d, err := load(); err == nil {
		return d, nil
	}
	url := f.base + ref + ".html"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "AssembleeWatch/1.0 (lecteur de données ouvertes)")
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w : %v", errNoDoc, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w (HTTP %d)", errNoDoc, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 40<<20))
	if err != nil {
		return nil, fmt.Errorf("%w : %v", errNoDoc, err)
	}
	return s.storeDoc(ref, time.Now().UTC().Format(time.RFC3339), body), nil
}

// docParserVersion changes whenever ParseDocHTML does: cached documents are
// then split again from their stored page, without downloading them.
const docParserVersion = 4

// storeDoc parses a page and caches both the page (gzip) and the result.
// A document version never changes once published, so it is kept for good.
func (s *Store) storeDoc(ref, fetched string, page []byte) *Doc {
	d := &Doc{Ref: ref, URL: defaultDocBase + ref + ".html", Articles: ParseDocHTML(string(page)), Fetched: fetched}
	if d.Articles == nil {
		d.Articles = []DocArticle{}
	}
	data, _ := json.Marshal(d)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(page)
	zw.Close()
	s.db.Exec(`INSERT OR REPLACE INTO od_docs (ref, fetched, data, html, version) VALUES (?,?,?,?,?)`, ref, fetched, string(data), buf.Bytes(), docParserVersion)
	return d
}

func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}
