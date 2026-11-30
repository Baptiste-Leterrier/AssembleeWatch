package main

import "testing"

func TestAnalyzeDispositif(t *testing.T) {
	cases := []struct {
		name          string
		in            string
		op            string
		added, remove int
		full          bool
		before, after string
	}{
		{"substitution", "À l’alinéa 3, substituer aux mots : « trois ans » les mots : « cinq années pleines ».",
			OpSubstitution, 3, 2, false, "trois ans", "cinq années pleines"},
		{"substitution singular", "À l'alinéa 2, substituer au mot « décret » les mots « décret en Conseil d’État ».",
			OpSubstitution, 5, 1, false, "décret", "décret en Conseil d’État"},
		{"montant", "Substituer au montant : « 12 000 000 » le montant : « 10 000 000 ».",
			OpSubstitution, 3, 3, false, "12 000 000", "10 000 000"},
		{"remplacer", "Remplacer les mots « avant le 1er janvier » par les mots « au plus tard le 1er juillet ».",
			OpSubstitution, 6, 4, false, "avant le 1er janvier", "au plus tard le 1er juillet"},
		{"supprimer mots", "À l’alinéa 4, supprimer les mots : « et des collectivités territoriales ».",
			OpSuppression, 0, 4, false, "et des collectivités territoriales", ""},
		{"supprimer article", "Supprimer cet article.", OpSuppression, 0, 0, true, "", ""},
		{"supprimer alinea", "Supprimer l’alinéa 7.", OpSuppression, 0, 0, true, "", ""},
		{"rediger", "Rédiger ainsi l’alinéa 2 : « Le ministre fixe les conditions. »",
			OpReecriture, 5, 0, false, "", "Le ministre fixe les conditions."},
		{"inserer", "Après l’alinéa 11, insérer l’alinéa suivant : « 11° Des satellites et de leurs opérateurs ».",
			OpInsertion, 7, 0, false, "", "11° Des satellites et de leurs opérateurs"},
		{"article additionnel sans guillemets", "I. – Le code de la route est ainsi modifié.\nII. – La perte de recettes est compensée.",
			OpInsertion, 16, 0, false, "", ""},
		{"straight quotes", `Remplacer les mots : "le lendemain de" par les mots :"deux cents quatre jours après"`,
			OpSubstitution, 5, 3, false, "le lendemain de", "deux cents quatre jours après"},
		{"passive", "Les mots « 28 juin » sont remplacés par les mots « 19 février ».",
			OpSubstitution, 2, 2, false, "28 juin", "19 février"},
		{"abrogation", "L'article 76 de la loi n° 2025-1403 est abrogé.", OpSuppression, 0, 0, true, "", ""},
		{"alinea sans article", "Supprimer alinéa 22.", OpSuppression, 0, 0, true, "", ""},
		{"rapport", "Dans un délai de six mois, le Gouvernement remet au Parlement un rapport sur les autoroutes.",
			OpRapport, 16, 0, false, "", ""},
		{"article libre", "Les entreprises sont redevables d’une contribution exceptionnelle.",
			OpInsertion, 8, 0, false, "", ""},
		{"two substitutions", "Substituer aux mots « un an » les mots « deux ans » et substituer aux mots « mois » les mots « semaines ».",
			OpSubstitution, 3, 3, false, "un an", "deux ans"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := AnalyzeDispositif(c.in, false)
			if d.Operation != c.op || d.WordsAdded != c.added || d.WordsRemoved != c.remove || d.FullRemoval != c.full {
				t.Errorf("got op=%s +%d -%d full=%v, want op=%s +%d -%d full=%v", d.Operation, d.WordsAdded, d.WordsRemoved, d.FullRemoval, c.op, c.added, c.remove, c.full)
			}
			if c.before != "" && d.Before != c.before {
				t.Errorf("before = %q, want %q", d.Before, c.before)
			}
			if c.after != "" && d.After != c.after {
				t.Errorf("after = %q, want %q", d.After, c.after)
			}
		})
	}
	if d := AnalyzeDispositif("", false); d.Operation != OpAucun {
		t.Errorf("empty op = %s", d.Operation)
	}
	if d := AnalyzeDispositif("", true); d.Operation != OpCredits {
		t.Errorf("credits op = %s", d.Operation)
	}
}

func TestPlainText(t *testing.T) {
	in := `<p style="x">Apr&#x00E8;s l&#x2019;alin&#x00E9;a&nbsp;11,</p><p>&#x00AB;&nbsp;11&#x00B0; Des satellites&nbsp;&#x00BB;.</p>`
	if got, want := PlainText(in), "Après l’alinéa 11,\n« 11° Des satellites »."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestNormalizeSearch(t *testing.T) {
	if got := NormalizeSearch("Sécurité Routière – Œuvre l’État"); got != "securite routiere – oeuvre l'etat" {
		t.Errorf("got %q", got)
	}
}
