# Indice de valeur parlementaire (IVP), version `ivp-1`

L'IVP note chaque député de 0 à 100 sur l'ensemble de la 17e législature. La règle est la même pour tous. Le calcul est fait par AssembléeWatch à chaque import des données ouvertes de l'Assemblée nationale. Il est exposé par l'API `/api/v1`, que consomme Hémicycle.

L'indice mesure une **activité législative** visible dans les données publiques. Il ne mesure pas la qualité politique des positions défendues ni le travail en circonscription.

## Objectifs

1. **Compter les amendements adoptés qui changent vraiment le texte.** Un député ne doit pas pouvoir être poussé artificiellement par des corrections de trois lettres, des amendements de coordination ou de pure rédaction.
2. **Valoriser les propositions de loi** déposées par le député et adoptées.
3. **Mesurer la régularité de la participation**, pas seulement un volume ponctuel.
4. **Mesurer la diversité des sujets traités.**
5. **Rendre l'indice difficile à manipuler par le volume.** Chaque composante a des rendements décroissants : déposer davantage ne suffit pas.

## Données utilisées

Toutes les données viennent de data.assemblee-nationale.fr (17e législature).

| Archive | Usage |
| --- | --- |
| Acteurs, mandats, organes (AMO30) | Députés, groupe, commission permanente, dates de mandat. La date retenue est la date de prise de fonction : elle compte pour les suppléants. |
| Dossiers législatifs | Type de texte (proposition ou projet de loi), premier auteur d'une proposition de loi, commission saisie au fond, adoption, promulgation |
| Amendements | Auteur (premier signataire), sort, dispositif, exposé sommaire |
| Scrutins | Vote nominatif de chaque député à chaque scrutin public |

## Les quatre composantes

Chaque composante est ramenée sur 100. L'indice est leur moyenne pondérée.

| Composante | Poids |
| --- | --- |
| C1, amendements substantiels adoptés | 35 % |
| C2, propositions de loi adoptées | 20 % |
| C3, participation régulière | 25 % |
| C4, diversité des sujets | 20 % |

Pour C1, C3 et C4, la transformation x / (x + médiane) donne 50 au député médian. Elle a des rendements décroissants : doubler son volume ne double jamais sa note.

### C1, amendements substantiels adoptés (35 %)

Seuls comptent les amendements adoptés dont le député est **premier signataire**. Chacun est pondéré par sa substance :

| Cas | Poids |
| --- | --- |
| Amendement cosmétique (voir ci-dessous) | 0 |
| Demande de rapport au Gouvernement | 0,25 |
| Suppression d'un article ou d'un alinéa entier | 1,5 |
| Transfert de crédits (loi de finances) | 1 |
| Dispositif non analysable | 0,5 |
| Autres | 0,5 + 0,25 × ln(1 + mots ajoutés + mots supprimés), plafonné à 2 |

Les amendements déposés en tant que **rapporteur** comptent pour moitié : ils sont adoptés dans 57 % des cas, contre 10 % pour les autres.

**Amendement cosmétique.** Un amendement est cosmétique si l'une de ces conditions est remplie :

- son exposé sommaire l'annonce comme rédactionnel, de coordination, de correction d'erreur matérielle, de mise en cohérence rédactionnelle, etc. ;
- il modifie **3 caractères ou moins** du texte : mot au pluriel, accent, virgule.

Le nombre de caractères est mesuré sur les passages cités entre guillemets. Pour une substitution, on compte la partie qui diffère, une fois retirés le début et la fin communs. Pour une insertion, on compte la longueur du texte inséré. Une virgule compte pour 1.

Le total pondéré est rapporté au nombre de mois de mandat, lissé par 3 mois vides : W / (mois + 3). Cela évite qu'un député arrivé il y a deux mois soit propulsé par un seul amendement. Le résultat x donne C1 = 100 × x / (x + médiane).

### C2, propositions de loi adoptées (20 %)

On retient les propositions de loi dont le député est **premier auteur** (champ `initiateur` des dossiers) :

- 3 points si la loi est promulguée ;
- 1 point si le texte a seulement été adopté par l'Assemblée.

La note est C2 = 100 × (1 − e^(−points/3)). Une loi promulguée vaut 63, deux lois 86.

### C3, participation régulière (25 %)

Une **semaine de séance** est une semaine avec au moins un scrutin public. Le député y est présent s'il a voté **en personne** au moins une fois, ou s'il a présidé la séance (il est alors officiellement « non-votant »).

La note est C3 = 70 × part des semaines de séance présentes + 30 × r / (r + médiane), avec :

- r = (votes personnels + ½ votes par délégation) / scrutins publics pendant son mandat ;
- les motions de censure exclues (seuls les « pour » y sont enregistrés) ;
- les scrutins où il est non-votant exclus du dénominateur.

La part des semaines pèse le plus lourd. Un député vote en moyenne à environ 23 % des scrutins publics, car beaucoup de scrutins sur amendements réunissent quelques dizaines de votants. La présence hebdomadaire mesure mieux la **régularité**.

### C4, diversité des sujets (20 %)

Le sujet d'un texte est approché par la **commission saisie au fond** à l'Assemblée. Il y a 8 commissions permanentes ; les autres cas sont regroupés en « commission spéciale ». Pour un amendement examiné en commission sur un texte sans commission au fond connue, on prend la commission d'examen.

Les contributions retenues sont les amendements déposés **non cosmétiques** (poids 1) et les propositions de loi déposées (poids 3). La note est :

C4 = 60 × (nombre effectif de sujets − 1) / 7 + 40 × D / (D + médiane), avec :

- nombre effectif de sujets = exp(entropie de Shannon de la répartition), entre 1 et 8 ;
- D = nombre de textes distincts travaillés.

## Population et rang

- **Population de référence** : les médianes et les rangs portent sur les députés en fonction ayant au moins un mois de mandat (572 au 27 novembre 2026).
- **Moins d'un mois de mandat** : le député est marqué `evaluable: false` et son indice vaut 0. Hémicycle le cote alors à la médiane en attendant.
- **Anciens députés** : ils gardent un indice calculé sur leur période de mandat, sans rang.

## Résultats sur les données du 27 novembre 2026

- **Répartition de l'indice** :

  | Minimum | 10e centile | Médiane | 90e centile | Maximum |
  | --- | --- | --- | --- | --- |
  | 8,6 | 22,7 | 43,2 | 58 | 72 |

- **Amendements écartés** : 3 254 amendements adoptés sur 18 463 sont cosmétiques, donc écartés de C1.
- **Effet anti-volume** : le plus gros déposant (2 636 amendements, 41 adoptés) est 300e. Le député qui compte le plus d'adoptions (501, dont 195 cosmétiques en tant que rapporteur) est 38e, pas 1er.
- **Propositions de loi** : 82 députés en fonction ont au moins une proposition de loi adoptée.
- **Cohérence avec l'ancien cours Hémicycle** : la corrélation de rang (Spearman) avec l'ancien score, fondé sur le volume d'amendements et les adoptions, est de 0,90.

## Limites

- **Rapport de forces.** L'adoption d'un amendement dépend aussi du rapport de forces. Au 27 novembre 2026, 2,9 % des amendements RN et 2,5 % des amendements UDR sont adoptés, contre 9 à 19 % pour les autres groupes. Leur composante C1 est donc basse, alors que leur participation (C3) est parmi les plus hautes. Les écarts entre groupes se lisent composante par composante. Une variante qui rapporterait C1 à la médiane du groupe serait possible, mais elle changerait le sens de l'indice : ce serait un choix éditorial à faire explicitement.
- **Pas de données exploitables sur la commission.** Les présences en commission et les questions au Gouvernement ne sont pas publiées en données ouvertes exploitables : la participation repose sur les scrutins publics.
- **Seul le premier signataire est crédité.** Ni les cosignataires d'un amendement, ni ceux d'une proposition de loi ne le sont.
- **Le sujet reste grossier.** Un projet de loi de finances compte pour un seul sujet, « Finances ».
- **Pas de correction pour les fonctions particulières.** Les présidents de groupe ou de commission ne sont pas corrigés. La présidente de l'Assemblée, qui ne vote ni ne dépose d'amendement, a un indice bas malgré une participation de 94,5 sur 100.
- **Détection des amendements cosmétiques heuristique.** Elle repose sur l'exposé sommaire, tronqué à 700 caractères, et sur le comptage de caractères.

## API (`/api/v1`)

| Point d'accès | Contenu |
| --- | --- |
| `GET /api/v1/meta` | Version de l'API et de la méthode, date du dernier import, volumes |
| `GET /api/v1/deputes` | Députés en fonction (`?actifs=0` pour tous) : identité, groupe, commission, `ivp`, `rang`, `percentile`, `evaluable`, `composantes[]` et `stats` (compteurs bruts) |
| `GET /api/v1/deputes/{id}` | Un député (`PA123` ou `123`), avec ses mandats |
| `GET /api/v1/amendements/recents` | Derniers amendements (`limit`, `depute`, `statut`, `depuis=AAAA-MM-JJ`) |
| `GET /api/v1/score/methode` | Cette règle, ses poids et ses limites, au format JSON |
| `GET /api/v1/censures` | Motions de censure votées : date, article 49 alinéa 2 ou 3, auteurs, voix pour, majorité requise, résultat, dossier lié |

- **Requêtes conditionnelles** : les réponses portent un `ETag`. Avec `If-None-Match`, le serveur répond `304` tant que les données n'ont pas changé.
- **Stabilité** : en v1, des champs peuvent être ajoutés, jamais renommés ni supprimés.
- **Versions** : toute modification de la règle change `score_version`. Le score est alors recalculé au démarrage, sans réimport.
