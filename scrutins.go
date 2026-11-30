package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// Public votes ("scrutins publics") of the 17e législature, with each
// deputy's individual position. Used for the participation indicator.

type odScrutinVote struct {
	Acteur     int64
	Position   string // pour | contre | abstention | non_votant
	Delegation bool
}

type odScrutin struct {
	Numero    int64
	Date      string
	Type      string // SPO | SPS | MOC
	DossierID string
	Titre     string
	Adopte    bool
	// Totals as announced (syntheseVote).
	Pour, Contre, Abstentions, Votants, Requis int
	Votes                                      []odScrutinVote
}

func importScrutins(ctx context.Context, path string, w *legisWriter, progress func(done, total int)) error {
	done := 0
	_, err := eachZipJSON(ctx, path, "json/", func(_ string, data []byte) error {
		s, err := parseScrutin(data)
		if err != nil || s.Numero == 0 {
			return nil // skip unreadable records, keep the import going
		}
		done++
		if done%1000 == 0 {
			progress(done, 0)
		}
		return w.scrutin(s)
	})
	return err
}

func parseScrutin(data []byte) (odScrutin, error) {
	var doc struct {
		S struct {
			Numero   json.RawMessage `json:"numero"`
			Date     json.RawMessage `json:"dateScrutin"`
			Titre    json.RawMessage `json:"titre"`
			TypeVote struct {
				Code string `json:"codeTypeVote"`
			} `json:"typeVote"`
			Sort struct {
				Code string `json:"code"`
			} `json:"sort"`
			Synthese struct {
				Votants  json.RawMessage `json:"nombreVotants"`
				Requis   json.RawMessage `json:"nbrSuffragesRequis"`
				Decompte struct {
					Pour        json.RawMessage `json:"pour"`
					Contre      json.RawMessage `json:"contre"`
					Abstentions json.RawMessage `json:"abstentions"`
				} `json:"decompte"`
			} `json:"syntheseVote"`
			Objet struct {
				Dossier json.RawMessage `json:"dossierLegislatif"`
			} `json:"objet"`
			Ventilation struct {
				Organe struct {
					Groupes struct {
						Groupe json.RawMessage `json:"groupe"`
					} `json:"groupes"`
				} `json:"organe"`
			} `json:"ventilationVotes"`
		} `json:"scrutin"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return odScrutin{}, err
	}
	d := doc.S
	n, _ := strconv.ParseInt(rawStr(d.Numero), 10, 64)
	s := odScrutin{Numero: n, Date: day(rawStr(d.Date)), Type: d.TypeVote.Code, Titre: rawStr(d.Titre),
		Adopte: strings.HasPrefix(strings.ToLower(d.Sort.Code), "adopt")}
	num := func(r json.RawMessage) int { n, _ := strconv.Atoi(rawStr(r)); return n }
	s.Votants, s.Requis = num(d.Synthese.Votants), num(d.Synthese.Requis)
	s.Pour, s.Contre, s.Abstentions = num(d.Synthese.Decompte.Pour), num(d.Synthese.Decompte.Contre), num(d.Synthese.Decompte.Abstentions)
	if len(d.Objet.Dossier) > 0 && d.Objet.Dossier[0] == '{' {
		var ref struct {
			Ref json.RawMessage `json:"dossierRef"`
		}
		json.Unmarshal(d.Objet.Dossier, &ref)
		s.DossierID = rawStr(ref.Ref)
	}
	for _, g := range rawList(d.Ventilation.Organe.Groupes.Groupe) {
		var grp struct {
			Vote struct {
				Nominatif map[string]json.RawMessage `json:"decompteNominatif"`
			} `json:"vote"`
		}
		if json.Unmarshal(g, &grp) != nil {
			continue
		}
		for key, pos := range map[string]string{"pours": "pour", "contres": "contre", "abstentions": "abstention", "nonVotants": "non_votant"} {
			raw := grp.Vote.Nominatif[key]
			if len(raw) == 0 || raw[0] != '{' {
				continue
			}
			var list struct {
				Votant json.RawMessage `json:"votant"`
			}
			if json.Unmarshal(raw, &list) != nil {
				continue
			}
			for _, v := range rawList(list.Votant) {
				var vt struct {
					Ref        json.RawMessage `json:"acteurRef"`
					Delegation json.RawMessage `json:"parDelegation"`
				}
				if json.Unmarshal(v, &vt) != nil {
					continue
				}
				if id := acteurNum(rawStr(vt.Ref)); id != 0 {
					s.Votes = append(s.Votes, odScrutinVote{Acteur: id, Position: pos, Delegation: rawStr(vt.Delegation) == "true"})
				}
			}
		}
	}
	return s, nil
}
