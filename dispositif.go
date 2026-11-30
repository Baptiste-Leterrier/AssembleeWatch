package main

import (
	"html"
	"regexp"
	"strings"
	"unicode"
)

// Amendment operations inferred from the "dispositif" (the operative text of
// an amendment). The open data never ships the original text of the bill, so
// the size of the change is measured from the quoted fragments the dispositif
// adds, removes or substitutes.
const (
	OpSubstitution = "substitution" // « X » replaced by « Y »
	OpSuppression  = "suppression"  // words, alinéas or a whole article removed
	OpInsertion    = "insertion"    // words, alinéas or a new article added
	OpReecriture   = "reecriture"   // "Rédiger ainsi …" / "Rétablir …"
	OpCredits      = "credits"      // budget amendment moving credits between programmes
	OpRapport      = "rapport"      // request for a government report (article additionnel)
	OpAucun        = "aucun"        // no dispositif published (e.g. inadmissible)
	OpAutre        = "autre"
)

// DispositifDiff is the measured change carried by one amendment.
type DispositifDiff struct {
	Operation    string
	WordsAdded   int
	WordsRemoved int
	// FullRemoval is true when a whole article / alinéa / chapter is removed:
	// the removed size is unknown (not in the dataset), so WordsRemoved stays 0.
	FullRemoval bool
	// Before/After hold the first representative fragment pair for display.
	Before, After string
	// Words is the length of the dispositif itself.
	Words int
}

var (
	reHTMLTag   = regexp.MustCompile(`(?s)<[^>]*>`)
	reWS        = regexp.MustCompile(`\s+`)
	reQuoted    = regexp.MustCompile(`«([^«»]*)»`)
	reWordToken = regexp.MustCompile(`[\p{L}\p{N}]+`)

	// "substituer aux mots : « X » les mots : « Y »", "au mot", "à la référence",
	// "au montant", "à la date", "au taux", "au nombre", "à l'année"…
	reSubst = regexp.MustCompile(`(?i)substituer\s+(?:aux?|à\s+la|à\s+l[’'])\s*[\p{L}\s]{0,40}?:?\s*«([^«»]*)»\s*,?\s*(?:les?|la|l[’'])\s*[\p{L}\s]{0,40}?:?\s*«([^«»]*)»`)
	// "les mots « X » sont remplacés par les mots « Y »"
	reReplPassive = regexp.MustCompile(`(?i)(?:les?|la|l[’'])\s*[\p{L}\s]{0,30}?:?\s*«([^«»]*)»\s*(?:est|sont)\s+remplacée?s?\s+par\s+[\p{L}\s’']{0,40}?:?\s*«([^«»]*)»`)
	// "remplacer les mots « X » par les mots « Y »"
	reRepl = regexp.MustCompile(`(?i)remplacer\s+[\p{L}\s’']{0,40}?:?\s*«([^«»]*)»\s*par\s+[\p{L}\s’']{0,40}?:?\s*«([^«»]*)»`)
	// "supprimer les mots : « X »", "supprimer le mot « X »", "supprimer la référence « X »"
	reSuppWords = regexp.MustCompile(`(?i)supprimer\s+(?:les?|la|l[’'])\s*(?:mots?|références?|phrases?|montants?|dates?)\s*:?\s*«([^«»]*)»`)
	// Whole-division removals.
	reSuppDivision = regexp.MustCompile(`(?i)(?:(?:est|sont)\s+abrogée?s?|supprimer\s+(?:(?:cet|ce|cette|l[’']|les?|la)\s*)?(?:article|alinéas?|chapitre|section|titre|division|phrase|dernière\s+phrase|première\s+phrase|seconde\s+phrase))`)
	reRapport      = regexp.MustCompile(`(?i)(?:remet|remettre|transmet|présente)\s+au\s+parlement\s+un\s+rapport|rapport\s+(?:est\s+)?remis\s+au\s+parlement`)
	reStraightQ    = regexp.MustCompile(`["“”]([^"“”«»]*)["“”]`)
	reRewrite      = regexp.MustCompile(`(?i)(?:rédiger\s+ainsi|rétablir\s+(?:cet|ce|cette|l[’']|les?|la))`)
	reInsert       = regexp.MustCompile(`(?i)(?:insérer|compléter|ajouter|après\s+l[’']article\s+[^,]+,\s*insérer|^i\.\s*[–-])`)
)

// PlainText strips tags, decodes entities and collapses whitespace.
func PlainText(s string) string {
	s = strings.ReplaceAll(s, "</p>", "\n")
	s = reHTMLTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, l := range lines {
		if l = strings.TrimSpace(reWS.ReplaceAllString(l, " ")); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// CountWords counts letter/number tokens.
func CountWords(s string) int { return len(reWordToken.FindAllStringIndex(s, -1)) }

func cleanFragment(s string) string { return strings.TrimSpace(reWS.ReplaceAllString(s, " ")) }

// AnalyzeDispositif measures the change made by an amendment's dispositif
// (already converted to plain text). credit is true for budget amendments
// whose dispositif is a credits table.
func AnalyzeDispositif(text string, credit bool) DispositifDiff {
	d := DispositifDiff{Words: CountWords(text)}
	if credit {
		d.Operation = OpCredits
		return d
	}
	if strings.TrimSpace(text) == "" {
		d.Operation = OpAucun
		return d
	}
	flat := reWS.ReplaceAllString(text, " ")
	flat = reStraightQ.ReplaceAllString(flat, "«$1»")
	consumed := make([]bool, len(flat)+1) // byte ranges already attributed
	mark := func(loc []int) {
		for i := loc[0]; i < loc[1]; i++ {
			consumed[i] = true
		}
	}
	setPair := func(b, a string) {
		if d.Before == "" && d.After == "" {
			d.Before, d.After = cleanFragment(b), cleanFragment(a)
		}
	}

	nSubst := 0
	for _, re := range []*regexp.Regexp{reSubst, reReplPassive, reRepl} {
		for _, m := range re.FindAllStringSubmatchIndex(flat, -1) {
			if consumed[m[0]] {
				continue
			}
			before, after := flat[m[2]:m[3]], flat[m[4]:m[5]]
			d.WordsRemoved += CountWords(before)
			d.WordsAdded += CountWords(after)
			setPair(before, after)
			mark(m[:2])
			nSubst++
		}
	}
	nSupp := 0
	for _, m := range reSuppWords.FindAllStringSubmatchIndex(flat, -1) {
		if consumed[m[0]] {
			continue
		}
		removed := flat[m[2]:m[3]]
		d.WordsRemoved += CountWords(removed)
		setPair(removed, "")
		mark(m[:2])
		nSupp++
	}
	if loc := reSuppDivision.FindStringIndex(flat); loc != nil && !consumed[loc[0]] {
		d.FullRemoval = true
		nSupp++
	}

	rewrite := reRewrite.MatchString(flat)
	insert := reInsert.MatchString(flat)
	// Remaining quoted fragments (not part of a substitution / removal) are
	// new text being written in.
	if rewrite || insert || (nSubst == 0 && nSupp == 0) {
		var added []string
		for _, m := range reQuoted.FindAllStringSubmatchIndex(flat, -1) {
			if consumed[m[0]] {
				continue
			}
			added = append(added, flat[m[2]:m[3]])
		}
		if len(added) == 0 && nSubst == 0 && nSupp == 0 {
			// Article additionnel written without quotes ("I. – Le code … est
			// ainsi modifié", "Le Gouvernement remet au Parlement un rapport…"):
			// the whole dispositif is new text.
			added = []string{flat}
		}
		for _, a := range added {
			d.WordsAdded += CountWords(a)
		}
		if len(added) > 0 {
			setPair("", strings.Join(added, " … "))
		}
	}

	switch {
	case reRapport.MatchString(flat) && nSubst == 0 && nSupp == 0:
		d.Operation = OpRapport
	case rewrite && nSubst == 0:
		d.Operation = OpReecriture
	case nSubst > 0:
		d.Operation = OpSubstitution
	case nSupp > 0 && d.WordsAdded == 0:
		d.Operation = OpSuppression
	case d.WordsAdded > 0:
		d.Operation = OpInsertion
	case nSupp > 0:
		d.Operation = OpSuppression
	default:
		d.Operation = OpAutre
	}
	return d
}

// NormalizeSearch lowercases and strips diacritics for accent-insensitive search.
func NormalizeSearch(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch r {
		case 'à', 'â', 'ä', 'á', 'ã':
			r = 'a'
		case 'é', 'è', 'ê', 'ë':
			r = 'e'
		case 'î', 'ï', 'í':
			r = 'i'
		case 'ô', 'ö', 'ó', 'õ':
			r = 'o'
		case 'ù', 'û', 'ü', 'ú':
			r = 'u'
		case 'ç':
			r = 'c'
		case 'ÿ':
			r = 'y'
		case 'œ':
			b.WriteString("oe")
			continue
		case 'æ':
			b.WriteString("ae")
			continue
		case '’':
			r = '\''
		}
		if unicode.IsSpace(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	return b.String()
}

var (
	reQuotedFr = regexp.MustCompile(`«([^»]*)»`)
	reInsertOp = regexp.MustCompile(`insérer|ajouter|compléter|supprimer les mots`)
	// Exposés that announce a purely formal change.
	reCosmetic = regexp.MustCompile(`(?i)r[ée]dactionnel|erreur(s)? mat[ée]rielle|amendement de (pure )?coordination|de coordination juridique|coquille|faute (de frappe|d'orthographe|d’orthographe)|correction d['’]une erreur|mise en coh[ée]rence r[ée]dactionnelle|harmonisation r[ée]dactionnelle|correction r[ée]dactionnelle|toilettage`)
)

// CharChange measures how many characters a dispositif changes in the
// amended text, from the quoted fragments (same rule as the Hémicycle
// "signes" counter): for a substitution, the length of the differing middle
// part once the common prefix and suffix are removed; for an insertion, the
// length of the inserted text; a short comma fix counts 1 (checked before
// insertions: the quoted word then only locates the comma). -1 when not measurable
// (whole-article deletions, rewrites without quotes, credits…).
func CharChange(text string) int {
	text = reStraightQ.ReplaceAllString(text, "«$1»")
	low := strings.ToLower(text)
	q := reQuotedFr.FindAllStringSubmatch(text, -1)
	switch {
	case len(q) == 2 && (strings.Contains(low, "substituer") || strings.Contains(low, "remplacer")):
		x, y := []rune(strings.TrimSpace(q[0][1])), []rune(strings.TrimSpace(q[1][1]))
		for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
			x, y = x[1:], y[1:]
		}
		for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
			x, y = x[:len(x)-1], y[:len(y)-1]
		}
		return max(len(x), len(y))
	case strings.Contains(low, "virgule") && len([]rune(text)) < 190:
		// Punctuation fix; quoted words only locate it ("après le mot « x »").
		return 1
	case len(q) > 0 && reInsertOp.MatchString(low):
		n := 0
		for _, v := range q {
			n += len([]rune(strings.TrimSpace(v[1])))
		}
		return n
	}
	return -1
}

// IsCosmetic flags amendments that do not change the substance of the law:
// announced as drafting / coordination / error fixes in their exposé, or
// changing at most 3 characters of the text.
func IsCosmetic(expose string, signes int, d DispositifDiff) bool {
	if reCosmetic.MatchString(expose) {
		return true
	}
	if d.FullRemoval {
		return false
	}
	return signes >= 0 && signes <= 3
}
