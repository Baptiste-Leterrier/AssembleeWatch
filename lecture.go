package main

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rebuilding what an amendment does to the text it amends. The dispositif
// follows the drafting conventions of the Assemblée ("À l'alinéa 5, après
// le mot : « vidéo », insérer les mots : « … »"): each instruction is read,
// the quoted fragment is looked up in the target alinéa, and the result is
// expressed as segments (unchanged, deleted, inserted), like a diff.
// Amendments are alternatives: each one is applied to the original text on
// its own, never on top of another.

type Seg struct {
	T string `json:"t"` // eq | del | ins
	S string `json:"s"`
}

type AmdtDiff struct {
	Alinea int      `json:"alinea"`           // target alinéa, 0 = the article as a whole
	Type   string   `json:"type"`             // modif | suppr | ajout | article_suppr | article_reecrit | article_ajout
	Segs   []Seg    `json:"segs,omitempty"`   // modif / suppr: the alinéa with the change
	Lignes []string `json:"lignes,omitempty"` // ajout / article_*: new alinéas
}

// ApplyResult: Etat is "ok" when every instruction was placed, "partiel"
// when some were, "non" when none could be (the dispositif is shown as is).
type ApplyResult struct {
	Diffs []AmdtDiff `json:"diffs"`
	Etat  string     `json:"etat"`
}

const qMark = "⟦"

var (
	reQuoteFr  = regexp.MustCompile(`«\s*((?:[^«»]|«[^«»]*»)*?)\s*»`)
	reQRef     = regexp.MustCompile(`⟦(\d+)⟧`)
	reClauseMk = regexp.MustCompile(`(?:^|\s)(?:[IVX]{1,5}|[A-H])\s*\.\s*[–-]\s*`)
	reSentence = regexp.MustCompile(`\.\s+(?:[–-]\s*)?[A-ZÀÂÉÈÊÎÔÙ]`)
	reTargetAl = regexp.MustCompile(`(?i)(?:(?:à|a|de|aux|sur)\s+)?(?:la\s+\S+\s+phrase\s+(?:de|du)\s+)?(?:l’\s*|les\s+)alinéas?\s+(\d+)(?:\s*(?:,|et|à)\s*(\d+))?(?:\s*(?:,|et|à)\s*(\d+))?`)
	reAlRange  = regexp.MustCompile(`(?i)alinéas\s+(\d+)\s+à\s+(\d+)`)
	insVerb    = `(?:insérer|ajouter|(?:est|sont)\s+(?:insérée?s?|ajoutée?s?))`
	reUnit     = `(?:(?:le|les|la|l’|du|des|au|aux)\s+)?(?:(?:seconde|deuxième|première|dernière|troisième)\s+occurrence\s+(?:du|des|de\s+la)\s+)?(?:mots?|références?|nombres?|chiffres?|signes?|lettres?|termes?|expressions?|dates?|années?|taux|montants?|sommes?|caractères?|ponctuation|phrases?|deux\s+fois\s+le\s+mot)?\s*:?\s*`

	reOpSubst     = regexp.MustCompile(`(?i)substituer\s+(?:à|au|aux)\s+` + reUnit + `⟦(\d+)⟧[^⟦]*?⟦(\d+)⟧`)
	reOpRepl      = regexp.MustCompile(`(?i)remplacer\s+` + reUnit + `⟦(\d+)⟧[^⟦]*?\bpar\b[^⟦]*?⟦(\d+)⟧`)
	reOpPassive   = regexp.MustCompile(`(?i)⟦(\d+)⟧\s*(?:est|sont)\s+remplacée?s?\s+par[^⟦]*?⟦(\d+)⟧`)
	reOpInsAfter  = regexp.MustCompile(`(?i)après\s+` + reUnit + `⟦(\d+)⟧[^⟦]*?` + insVerb + `[^⟦]*?⟦(\d+)⟧`)
	reOpInsBefore = regexp.MustCompile(`(?i)avant\s+` + reUnit + `⟦(\d+)⟧[^⟦]*?` + insVerb + `[^⟦]*?⟦(\d+)⟧`)
	reOpSuppPass  = regexp.MustCompile(`(?i)⟦(\d+)⟧\s*(?:est|sont)\s+supprimée?s?`)
	reOpSuppWords = regexp.MustCompile(`(?i)supprimer\s+` + reUnit + `⟦(\d+)⟧`)
	reOpComplete  = regexp.MustCompile(`(?i)compléter\s+([^⟦]*?)\s+par\s+([^⟦]*?)((?:⟦\d+⟧\s*)+)`)
	reOpRewrite   = regexp.MustCompile(`(?i)(?:rédiger\s+ainsi|rétablir)\s+([^⟦:]*?)\s*(?:dans\s+la\s+rédaction\s+suivante\s*)?:?\s*((?:⟦\d+⟧\s*)+)`)
	reOpInsAl     = regexp.MustCompile(`(?i)(après|avant)\s+l’alinéa\s+(\d+)\s*,?\s*(?:insérer|ajouter)\s+[^⟦]*?((?:⟦\d+⟧\s*)+)`)
	reOpSuppAl    = regexp.MustCompile(`(?i)supprimer\s+(?:(cet\s+alinéa|ces\s+alinéas)|l’alinéa\s+(\d+)|les\s+alinéas\s+(\d+)\s*(?:à|et)\s*(\d+))`)
	reOpSuppPhr   = regexp.MustCompile(`(?i)supprimer\s+la\s+(première|deuxième|seconde|troisième|avant-dernière|dernière)\s+phrase`)
	reOpSuppArt   = regexp.MustCompile(`(?i)supprimer\s+(?:cet\s+article|l’article)`)
	reOpArtAdd    = regexp.MustCompile(`(?i)(?:après|avant)\s+l’article\s+[^,⟦]+,\s*(?:insérer|ajouter)\s+[^⟦]*?((?:⟦\d+⟧\s*)+)`)
	reArtWord     = regexp.MustCompile(`(?i)^article\s`)
	reOpSubstAl   = regexp.MustCompile(`(?i)substituer\s+((?:à\s+l’alinéa\s+\d+|aux\s+alinéas\s+\d+\s*(?:à|et)\s*\d+|à\s+(?:la|les)\s+(?:première|deuxième|seconde|troisième|dernière|avant-dernière)\s+phrases?[^⟦]*?))\s+(?:l’alinéa|les\s+\S+\s+alinéas|la\s+phrase|les\s+\S+\s+phrases|l’|les)[^⟦]*?((?:⟦\d+⟧\s*)+)`)
	reRewriteObj  = regexp.MustCompile(`(?i)^(?:à\s+|aux\s+)?(?:cet\s+alinéa|ces\s+alinéas|l’alinéa(?:\s+\d+)?|(?:les\s+)?alinéas\s+\d+\s*(?:à|et)\s*\d+|cet\s+article|l’article)$`)
	reVerb        = regexp.MustCompile(`(?i)\b(?:insérer|insérée?s?|substituer|supprimer|supprimée?s?|compléter|complétée?s?|rédiger|rédigée?s?|rétablir|remplacer|remplacée?s?|ajouter|abrogée?s?|modifiée?s?)\b`)
	reBlockIntro  = regexp.MustCompile(`(?i)(?:alinéas?\s+suivants?|ainsi\s+rédigée?s?|rédaction\s+suivante|articles?\s+suivants?|phrases?\s+suivantes?|°\s+suivants?|^(?:[IVX]+\s*\.?\s*[–-]\s*)?(?:rédiger\s+ainsi|rétablir)\b.*)\s*:\s*$`)
	reWholeArt    = regexp.MustCompile(`(?i)(?:rédiger\s+ainsi|rétablir)\s+(?:ainsi\s+)?(?:cet|l’)\s*article`)
	reStraightQt  = regexp.MustCompile(`"([^"]{1,400})"`)
	reOpAtStart   = regexp.MustCompile(`(?i)au\s+début\s+(?:de\s+(?:l’alinéa\s+\d+|cet\s+alinéa|la\s+\S+\s+phrase[^,⟦]*))?\s*,?\s*[^⟦]*?` + insVerb + `[^⟦]*?⟦(\d+)⟧`)
	reOpPhraseIns = regexp.MustCompile(`(?i)(après|avant)\s+la\s+(première|deuxième|seconde|troisième|avant-dernière|dernière)\s+phrase[^⟦]*?` + insVerb + `[^⟦]*?((?:⟦\d+⟧\s*)+)`)
	reOpCompPass  = regexp.MustCompile(`(?i)(?:l’alinéa\s+\d+|cet\s+alinéa|la\s+\S+\s+phrase[^⟦]*?)\s+est\s+complétée?\s+par\s+([^⟦]*?)((?:⟦\d+⟧\s*)+)`)
	reClauseLine  = regexp.MustCompile(`^(?:[IVX]{1,5}|[A-H])\s*\.?\s*[–-]\s|^En\s+conséquence`)
	rePhraseObj   = regexp.MustCompile(`(première|deuxième|seconde|troisième|avant-dernière|dernière)\s+phrase`)
	reEndPunct    = regexp.MustCompile(`\s*[.;:]?\s*(?:»\s*)?$`)
)

// alinea text with its pending change.
type alEdit struct{ segs []Seg }

func newAlEdit(text string) *alEdit { return &alEdit{segs: []Seg{{"eq", text}}} }

func (e *alEdit) current() string {
	var b strings.Builder
	for _, s := range e.segs {
		if s.T != "del" {
			b.WriteString(s.S)
		}
	}
	return b.String()
}

func (e *alEdit) changed() bool {
	for _, s := range e.segs {
		if s.T != "eq" {
			return true
		}
	}
	return false
}

// replace turns current[start:end] (byte offsets) into ins.
func (e *alEdit) replace(start, end int, ins string) {
	var out []Seg
	pos, done := 0, false
	emit := func(t, s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].T == t {
			out[n-1].S += s
			return
		}
		out = append(out, Seg{t, s})
	}
	for _, s := range e.segs {
		if s.T == "del" {
			emit("del", s.S)
			continue
		}
		l := len(s.S)
		a, b := clamp(start-pos, 0, l), clamp(end-pos, 0, l)
		emit(s.T, s.S[:a])
		if s.T == "eq" {
			emit("del", s.S[a:b])
		}
		if !done && end >= pos && end <= pos+l {
			emit("ins", ins)
			done = true
		}
		emit(s.T, s.S[b:])
		pos += l
	}
	if !done {
		emit("ins", ins)
	}
	e.segs = out
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

// find locates the nth occurrence of frag in the current text, as whole
// words ("ou" is not found inside "mourir"): exact case first, then
// ignoring case.
func (e *alEdit) find(frag string, nth int) (int, int, bool) {
	cur := e.current()
	if frag == "" {
		return 0, 0, false
	}
	for _, fold := range []bool{false, true} {
		hay, f := cur, frag
		if fold {
			hay, f = strings.ToLower(cur), strings.ToLower(frag)
			if len(hay) != len(cur) {
				continue // case folding changed byte offsets
			}
		}
		from, k := 0, 0
		for {
			i := strings.Index(hay[from:], f)
			if i < 0 {
				break
			}
			a, b := from+i, from+i+len(f)
			if wordEdge(hay, a, b, f) {
				if k == nth {
					return a, b, true
				}
				k++
			}
			from = a + 1
		}
	}
	return 0, 0, false
}

// wordEdge: the match does not cut a word on either side.
func wordEdge(s string, a, b int, f string) bool {
	first, _ := utf8.DecodeRuneInString(f)
	last, _ := utf8.DecodeLastRuneInString(f)
	if a > 0 && isWordRune(first) {
		if r, _ := utf8.DecodeLastRuneInString(s[:a]); isWordRune(r) {
			return false
		}
	}
	if b < len(s) && isWordRune(last) {
		if r, _ := utf8.DecodeRuneInString(s[b:]); isWordRune(r) {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// joinIns decides the spacing of inserted words.
func joinBefore(ins string) string {
	if ins == "" || strings.ContainsAny(ins[:1], ",.;:)") {
		return ins
	}
	return " " + ins
}

func sentenceBounds(text, which string) (int, int, bool) {
	var starts []int
	starts = append(starts, 0)
	for i := 0; i < len(text)-2; i++ {
		if (text[i] == '.' || text[i] == ';') && text[i+1] == ' ' {
			starts = append(starts, i+2)
		}
	}
	idx := map[string]int{"première": 0, "deuxième": 1, "seconde": 1, "troisième": 2}[strings.ToLower(which)]
	switch strings.ToLower(which) {
	case "dernière":
		idx = len(starts) - 1
	case "avant-dernière":
		idx = len(starts) - 2
	}
	if idx < 0 {
		return 0, 0, false
	}
	if idx >= len(starts) {
		return 0, 0, false
	}
	end := len(text)
	if idx+1 < len(starts) {
		end = starts[idx+1]
	}
	return starts[idx], end, true
}

var ordinals = map[string]int{"un": 1, "une": 1, "deux": 2, "trois": 3, "quatre": 4, "cinq": 5, "six": 6, "sept": 7, "huit": 8, "neuf": 9, "dix": 10}

// ApplyDispositif applies an amendment to its article. pointer is the
// alinéa named in the amendment's metadata (0 when none).
func ApplyDispositif(dispositif string, art *DocArticle, pointer int) ApplyResult {
	text, quotes := extractQuotes(dispositif)
	q := func(s string) string {
		n, _ := strconv.Atoi(s)
		if n < len(quotes) {
			return strings.ReplaceAll(quotes[n], "\n", " ")
		}
		return ""
	}
	qs := func(s string) []string {
		var out []string
		for _, m := range reQRef.FindAllStringSubmatch(s, -1) {
			n, _ := strconv.Atoi(m[1])
			if n < len(quotes) {
				out = append(out, strings.Split(quotes[n], "\n")...)
			}
		}
		return out
	}

	byN := map[int]int{}
	last := 0
	if art != nil {
		for i, a := range art.Alineas {
			if a.N > 0 {
				byN[a.N] = i
				last = max(last, a.N)
			}
		}
	}
	edits := map[int]*alEdit{}
	edit := func(n int) *alEdit {
		if e, ok := edits[n]; ok {
			return e
		}
		i, ok := byN[n]
		if !ok {
			return nil
		}
		e := newAlEdit(art.Alineas[i].Texte)
		edits[n] = e
		return e
	}
	var res ApplyResult
	var extra []AmdtDiff
	deleted := map[int]bool{}
	placed, total := 0, 0

	for _, clause := range splitClauses(text) {
		low := strings.ToLower(clause)
		if strings.TrimSpace(low) == "" {
			continue
		}
		// Additional article.
		if m := reOpArtAdd.FindStringSubmatch(clause); m != nil {
			total++
			lines := qs(m[1])
			if len(lines) > 0 && reArtWord.MatchString(lines[0]) {
				lines = lines[1:]
			}
			extra = append(extra, AmdtDiff{Type: "article_ajout", Lignes: lines})
			placed++
			continue
		}
		if reOpSuppArt.MatchString(clause) && !strings.Contains(low, "alinéa") {
			total++
			if art != nil {
				extra = append(extra, AmdtDiff{Type: "article_suppr"})
				placed++
			}
			continue
		}
		// A clause with no instruction ("II. – La perte de recettes … est
		// compensée …") adds its own text at the end of the article.
		if art != nil && reClauseMk.MatchString(clause) && len(clause) > 25 && !strings.Contains(clause, qMark) && !reVerb.MatchString(clause) {
			total++
			extra = append(extra, AmdtDiff{Alinea: last, Type: "ajout", Lignes: []string{clause}})
			placed++
			continue
		}
		// Target alinéas of the clause.
		var targets []int
		if m := reAlRange.FindStringSubmatch(clause); m != nil {
			a, _ := strconv.Atoi(m[1])
			b, _ := strconv.Atoi(m[2])
			for n := a; n <= b && n-a < 200; n++ {
				targets = append(targets, n)
			}
		} else if m := reTargetAl.FindStringSubmatch(clause); m != nil {
			for _, g := range m[1:] {
				if n, err := strconv.Atoi(g); err == nil {
					targets = append(targets, n)
				}
			}
		}
		explicit := len(targets) > 0
		if len(targets) == 0 {
			switch {
			case pointer > 0:
				targets = []int{pointer}
			case last == 1 || (art != nil && len(art.Alineas) == 1):
				targets = []int{1}
			}
		}

		// Whole-article rewrite.
		if m := reOpRewrite.FindStringSubmatch(clause); m != nil && strings.Contains(strings.ToLower(m[1]), "article") {
			total++
			if art != nil {
				lines := qs(m[2])
				if len(lines) > 0 && reArtWord.MatchString(lines[0]) {
					lines = lines[1:]
				}
				extra = append(extra, AmdtDiff{Type: "article_reecrit", Lignes: lines})
				placed++
			}
			continue
		}
		// New alinéas after / before an alinéa.
		if m := reOpInsAl.FindStringSubmatch(clause); m != nil {
			total++
			n, _ := strconv.Atoi(m[2])
			if strings.EqualFold(m[1], "avant") {
				n--
			}
			if _, ok := byN[n]; ok || n == 0 {
				extra = append(extra, AmdtDiff{Alinea: n, Type: "ajout", Lignes: qs(m[3])})
				placed++
			}
			continue
		}
		// Whole alinéas removed.
		if m := reOpSuppAl.FindStringSubmatch(clause); m != nil {
			total++
			ns := targets
			if m[2] != "" {
				n, _ := strconv.Atoi(m[2])
				ns = []int{n}
			} else if m[3] != "" {
				a, _ := strconv.Atoi(m[3])
				b, _ := strconv.Atoi(m[4])
				ns = nil
				step := b - a
				if strings.Contains(strings.ToLower(m[0]), " et ") {
					ns = []int{a, b}
				} else {
					for k := 0; k <= step && k < 200; k++ {
						ns = append(ns, a+k)
					}
				}
			}
			ok := false
			for _, n := range ns {
				if _, found := byN[n]; found {
					deleted[n] = true
					ok = true
				}
			}
			if ok {
				placed++
			}
			continue
		}
		// Alinéa rewrite (whole alinéa or one sentence); "substituer aux
		// alinéas 2 à 5 les quatre alinéas suivants" is one too.
		m := reOpRewrite.FindStringSubmatch(clause)
		if m == nil {
			if sm := reOpSubstAl.FindStringSubmatch(clause); sm != nil {
				m = []string{sm[0], sm[1], sm[2]}
			}
		}
		if m != nil {
			total++
			obj := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m[1]), "ainsi")))
			lines := qs(m[2])
			if !reRewriteObj.MatchString(obj) && !rePhraseObj.MatchString(obj) {
				continue // "rétablir le 1° de l’alinéa 2…": a part we do not cut out
			}
			ok := false
			if len(targets) > 0 && len(lines) > 0 {
				if pm := rePhraseObj.FindStringSubmatch(obj); pm != nil {
					if e := edit(targets[0]); e != nil {
						if a, b, found := sentenceBounds(e.current(), pm[1]); found {
							e.replace(a, b, strings.Join(lines, " ")+" ")
							ok = true
						}
					}
				} else {
					first := targets[0]
					if e := edit(first); e != nil {
						cur := e.current()
						e.replace(0, len(cur), lines[0])
						ok = true
						for _, n := range targets[1:] {
							if _, found := byN[n]; found {
								deleted[n] = true
							}
						}
						if len(lines) > 1 {
							extra = append(extra, AmdtDiff{Alinea: targets[len(targets)-1], Type: "ajout", Lignes: lines[1:]})
						}
					}
				}
			}
			if ok {
				placed++
			}
			continue
		}
		if m := reOpSuppPhr.FindStringSubmatch(clause); m != nil {
			total++
			if len(targets) > 0 {
				if e := edit(targets[0]); e != nil {
					if a, b, found := sentenceBounds(e.current(), m[1]); found {
						e.replace(a, b, "")
						placed++
					}
				}
			}
			continue
		}
		if m := reOpPhraseIns.FindStringSubmatch(clause); m != nil {
			total++
			if len(targets) > 0 {
				if e := edit(targets[0]); e != nil {
					if a, b, found := sentenceBounds(e.current(), m[2]); found {
						ins := strings.Join(qs(m[3]), " ")
						if strings.EqualFold(m[1], "avant") {
							e.replace(a, a, ins+" ")
						} else {
							cur := e.current()
							if b >= len(cur) {
								e.replace(b, b, " "+ins)
							} else {
								e.replace(b, b, ins+" ")
							}
						}
						placed++
					}
				}
			}
			continue
		}
		if m := reOpAtStart.FindStringSubmatch(clause); m != nil {
			total++
			if len(targets) > 0 {
				if e := edit(targets[0]); e != nil {
					cur := e.current()
					at := 0
					if strings.HasPrefix(cur, "« ") {
						at = len("« ")
					}
					e.replace(at, at, q(m[1])+" ")
					placed++
				}
			}
			continue
		}
		if m := reOpCompPass.FindStringSubmatch(clause); m != nil {
			clause = "Compléter cet alinéa par " + m[1] + m[2]
		}
		// "Compléter … par …": words at the end of the alinéa, a sentence
		// after it, or new alinéas at the end of the article.
		if m := reOpComplete.FindStringSubmatch(clause); m != nil {
			total++
			obj, kind := strings.ToLower(m[1]), strings.ToLower(m[2])
			lines := qs(m[3])
			switch {
			case strings.Contains(obj, "article") || strings.Contains(kind, "alinéa") || strings.Contains(kind, "°"):
				after := last
				if !strings.Contains(obj, "article") && len(targets) > 0 {
					after = targets[0]
				}
				extra = append(extra, AmdtDiff{Alinea: after, Type: "ajout", Lignes: lines})
				placed++
			case len(targets) > 0:
				if e := edit(targets[0]); e != nil {
					cur := e.current()
					ins := strings.Join(lines, " ")
					if strings.Contains(kind, "phrase") {
						e.replace(len(cur), len(cur), " "+ins)
					} else {
						end := reEndPunct.FindStringIndex(cur)
						at := len(cur)
						if end != nil {
							at = end[0]
						}
						e.replace(at, at, joinBefore(ins))
					}
					placed++
				}
			}
			continue
		}
		// Word-level operations, possibly several in one clause, possibly
		// on several alinéas ("aux alinéas 3 et 5, substituer…").
		type op struct {
			pos      int
			kind     string
			from, to string
			nth      int
		}
		var ops []op
		nthOf := func(s string) int {
			if strings.Contains(strings.ToLower(s), "seconde occurrence") || strings.Contains(strings.ToLower(s), "deuxième occurrence") {
				return 1
			}
			return 0
		}
		for _, x := range []struct {
			re   *regexp.Regexp
			kind string
		}{{reOpSubst, "repl"}, {reOpRepl, "repl"}, {reOpPassive, "repl"}, {reOpInsAfter, "after"}, {reOpInsBefore, "before"}} {
			for _, idx := range x.re.FindAllStringSubmatchIndex(clause, -1) {
				ops = append(ops, op{idx[0], x.kind, q(clause[idx[2]:idx[3]]), q(clause[idx[4]:idx[5]]), nthOf(clause[idx[0]:idx[1]])})
			}
		}
		for _, idx := range reOpSuppPass.FindAllStringSubmatchIndex(clause, -1) {
			ops = append(ops, op{idx[0], "del", q(clause[idx[2]:idx[3]]), "", 0})
		}
		for _, idx := range reOpSuppWords.FindAllStringSubmatchIndex(clause, -1) {
			ops = append(ops, op{idx[0], "del", q(clause[idx[2]:idx[3]]), "", nthOf(clause[idx[0]:idx[1]])})
		}
		if len(ops) == 0 {
			total++ // an instruction we do not read
			continue
		}
		// keep source order, drop overlaps (a substitution also looks like
		// "supprimer" to nobody, but "après … insérer" may contain "avant")
		sortOps := ops[:0]
		seen := map[int]bool{}
		for _, o := range ops {
			if !seen[o.pos] {
				seen[o.pos] = true
				sortOps = append(sortOps, o)
			}
		}
		ops = sortOps
		for i := 1; i < len(ops); i++ {
			for j := i; j > 0 && ops[j].pos < ops[j-1].pos; j-- {
				ops[j], ops[j-1] = ops[j-1], ops[j]
			}
		}
		for _, o := range ops {
			total++
			ok := false
			search := targets
			if !explicit && art != nil {
				// the pointer may be off: look through the whole article,
				// pointed alinéa first
				for _, a := range art.Alineas {
					if a.N > 0 && (len(targets) == 0 || a.N != targets[0]) {
						search = append(search, a.N)
					}
				}
			}
			for _, n := range search {
				e := edit(n)
				if e == nil {
					continue
				}
				a, b, found := e.find(o.from, o.nth)
				if !found {
					continue
				}
				switch o.kind {
				case "repl":
					e.replace(a, b, o.to)
				case "del":
					// remove one adjacent space too
					cur := e.current()
					if b < len(cur) && cur[b] == ' ' {
						b++
					} else if a > 0 && cur[a-1] == ' ' {
						a--
					}
					e.replace(a, b, "")
				case "after":
					e.replace(b, b, joinBefore(o.to))
				case "before":
					e.replace(a, a, o.to+" ")
				}
				ok = true
				if !explicit {
					break // one place only when the alinéa was not named
				}
			}
			if ok {
				placed++
			}
		}
	}

	// Collect per-alinéa diffs in text order.
	if art != nil {
		for _, a := range art.Alineas {
			if a.N == 0 {
				continue
			}
			if deleted[a.N] {
				res.Diffs = append(res.Diffs, AmdtDiff{Alinea: a.N, Type: "suppr", Segs: []Seg{{"del", a.Texte}}})
				continue
			}
			if e, ok := edits[a.N]; ok && e.changed() {
				res.Diffs = append(res.Diffs, AmdtDiff{Alinea: a.N, Type: "modif", Segs: e.segs})
			}
		}
	}
	res.Diffs = append(res.Diffs, extra...)
	switch {
	case total > 0 && placed >= total:
		res.Etat = "ok"
	case placed > 0:
		res.Etat = "partiel"
	default:
		res.Etat = "non"
	}
	return res
}

// splitClauses cuts a dispositif into instructions: "I. – …", "II. – …",
// or sentences (quoted fragments are already replaced by markers).
func splitClauses(s string) []string {
	// keep the marker ("II. –") at the head of its clause; its full stop
	// is hidden from the sentence splitter
	s = reClauseMk.ReplaceAllStringFunc(s, func(m string) string {
		return "\x00" + strings.ReplaceAll(strings.TrimSpace(m), ".", "\x01") + " "
	})
	var b strings.Builder
	prev := 0
	for _, m := range reSentence.FindAllStringIndex(s, -1) {
		// cut after the full stop, keep the capital letter
		_, size := utf8.DecodeLastRuneInString(s[m[0]:m[1]])
		cut := m[1] - size
		b.WriteString(s[prev : m[0]+1])
		b.WriteByte(0)
		prev = cut
	}
	b.WriteString(s[prev:])
	var out []string
	for _, c := range strings.Split(b.String(), "\x00") {
		if c = strings.TrimSpace(strings.ReplaceAll(c, "\x01", ".")); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// extractQuotes replaces the quoted fragments of a dispositif by markers.
// A quotation of whole alinéas ("insérer les deux alinéas suivants :")
// opens « on every line and closes » only on the last one: such a block is
// one marker whose value holds one line per alinéa.
func extractQuotes(dispositif string) (string, []string) {
	var lines []string
	for _, l := range strings.Split(dispositif, "\n") {
		if l = normText(l); l != "" {
			lines = append(lines, reStraightQt.ReplaceAllString(l, "« $1 »"))
		}
	}
	var quotes []string
	var b strings.Builder
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		b.WriteString(l)
		b.WriteByte(' ')
		if !reBlockIntro.MatchString(l) || i+1 >= len(lines) {
			continue
		}
		quoted := strings.HasPrefix(lines[i+1], "«")
		whole := reWholeArt.MatchString(l) // a new article: every line that follows
		var block []string
		j := i + 1
		for ; j < len(lines); j++ {
			if !whole && (reClauseLine.MatchString(lines[j]) || (quoted && !strings.HasPrefix(lines[j], "«"))) {
				break
			}
			block = append(block, stripQuoteLine(lines[j]))
		}
		quotes = append(quotes, strings.Join(block, "\n"))
		b.WriteString(qMark + strconv.Itoa(len(quotes)-1) + "⟧ ")
		i = j - 1
	}
	text := reQuoteFr.ReplaceAllStringFunc(b.String(), func(m string) string {
		sub := reQuoteFr.FindStringSubmatch(m)
		quotes = append(quotes, strings.TrimSpace(sub[1]))
		return qMark + strconv.Itoa(len(quotes)-1) + "⟧"
	})
	return strings.TrimSpace(text), quotes
}

var reTrailQuote = regexp.MustCompile(`\s*»\s*[.;,]?\s*$`)

// stripQuoteLine removes the opening « of a quoted alinéa and the closing »
// when it is not part of a citation inside the line.
func stripQuoteLine(l string) string {
	l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "«"))
	if strings.Count(l, "»") > strings.Count(l, "«") {
		l = reTrailQuote.ReplaceAllString(l, "")
	}
	return strings.TrimSpace(l)
}

// ArticleAddDiff: an additional article's dispositif is the article itself.
func ArticleAddDiff(dispositif string) ApplyResult {
	var lines []string
	for _, l := range strings.Split(dispositif, "\n") {
		if l = normText(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return ApplyResult{Etat: "non", Diffs: []AmdtDiff{}}
	}
	return ApplyResult{Etat: "ok", Diffs: []AmdtDiff{{Type: "article_ajout", Lignes: lines}}}
}
