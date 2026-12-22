// Legislature analytics (17e législature, open data AN) — Alpine mixin.
// Every view reads the same filter set (F); every chart has a table twin.
(function () {
  'use strict';
  const fmt = () => window.Charts.fmt;
  const raw = v => (window.Alpine && Alpine.raw) ? Alpine.raw(v) : v;
  const normS = s => (s || '').toString().normalize('NFD').replace(/[̀-ͯ]/g, '').toLowerCase();
  const MOIS = ['janv.', 'févr.', 'mars', 'avr.', 'mai', 'juin', 'juil.', 'août', 'sept.', 'oct.', 'nov.', 'déc.'];
  const MOIS_LONG = ['janvier', 'février', 'mars', 'avril', 'mai', 'juin', 'juillet', 'août', 'septembre', 'octobre', 'novembre', 'décembre'];
  const JOURS = ['dimanche', 'lundi', 'mardi', 'mercredi', 'jeudi', 'vendredi', 'samedi'];
  const monthLabel = p => { const [y, m] = p.split('-'); return MOIS[+m - 1] + ' ' + y.slice(2); };
  const monthLong = p => { const [y, m] = p.split('-'); return MOIS_LONG[+m - 1] + ' ' + y; };
  const v = n => getComputedStyle(document.documentElement).getPropertyValue(n).trim();

  const STATUTS = [
    { id: 'adopte', label: 'Adoptés' }, { id: 'rejete', label: 'Rejetés' }, { id: 'irrecevable', label: 'Irrecevables' },
    { id: 'tombe', label: 'Tombés' }, { id: 'non_soutenu', label: 'Non soutenus' }, { id: 'retire', label: 'Retirés' }, { id: 'en_cours', label: 'En cours' },
  ];
  const OPERATIONS = [
    { id: 'insertion', label: 'Ajout de texte' }, { id: 'substitution', label: 'Remplacement de mots' }, { id: 'suppression', label: 'Suppression' },
    { id: 'reecriture', label: 'Réécriture / rétablissement' }, { id: 'rapport', label: 'Demande de rapport' }, { id: 'credits', label: 'Transfert de crédits' },
    { id: 'aucun', label: 'Sans dispositif publié' }, { id: 'autre', label: 'Autre' },
  ];
  const TEXTE_STATUTS = [
    { id: 'promulgue', label: 'Promulgué' }, { id: 'adopte', label: 'Adopté par l’AN' }, { id: 'rejete', label: 'Rejeté par l’AN' },
    { id: 'en_cours', label: 'En cours' }, { id: 'interrompu', label: 'Examen interrompu', hint: 'Discuté en séance sans vote final, rien depuis plus d’un mois' },
    { id: 'non_examine', label: 'Jamais examiné', hint: 'Déposé depuis plus de six mois, aucune réunion ni séance' },
    { id: 'en_sommeil', label: 'Sans activité', hint: 'Aucun acte depuis plus d’un an' },
    { id: 'retire', label: 'Retiré' }, { id: 'publie', label: 'Rapport publié' },
    { id: 'censure_rejetee', label: 'Censure rejetée' }, { id: 'censure_adoptee', label: 'Censure adoptée' },
  ];
  const GROUP_METRICS = [
    { id: 'n', label: 'Amendements déposés', f: 'int' },
    { id: 'amendements_par_depute', label: 'Amendements par député auteur', f: 'dec' },
    { id: 'taux_adoption', label: 'Taux d’adoption (sur déposés)', f: 'pct' },
    { id: 'taux_succes', label: 'Taux de succès (adoptés / mis aux voix)', f: 'pct' },
    { id: 'taux_irrecevabilite', label: 'Taux d’irrecevabilité', f: 'pct' },
    { id: 'moy_mots_ajoutes', label: 'Mots ajoutés par amendement (moy.)', f: 'dec' },
    { id: 'moy_mots_supprimes', label: 'Mots supprimés par amendement (moy.)', f: 'dec' },
    { id: 'moy_cosignataires', label: 'Cosignataires par amendement (moy.)', f: 'dec' },
    { id: 'demandes_rapport', label: 'Demandes de rapport', f: 'int' },
    { id: 'mots_ajoutes_adoptes', label: 'Mots inscrits par les amendements adoptés', f: 'int' },
  ];
  const DEPUTE_COLS = [
    { id: 'ivp', label: 'IVP', f: 'dec' },
    { id: 'n', label: 'Déposés', f: 'int' }, { id: 'adoptes', label: 'Adoptés', f: 'int' },
    { id: 'taux_adoption', label: 'Adoption', f: 'pct' }, { id: 'taux_succes', label: 'Succès', f: 'pct' },
    { id: 'moy_mots_ajoutes', label: 'Mots +', f: 'dec' }, { id: 'moy_mots_supprimes', label: 'Mots −', f: 'dec' },
    { id: 'taux_irrecevabilite', label: 'Irrecev.', f: 'pct' }, { id: 'demandes_rapport', label: 'Rapports', f: 'int' },
    { id: 'cosignes', label: 'Cosignés', f: 'int' },
  ];

  // Insert empty months so the time axis stays continuous.
  function fillMonths(points) {
    if (!points || points.length < 2) return points || [];
    const by = Object.fromEntries(points.map(p => [p.periode, p]));
    const out = [];
    let [y, m] = points[0].periode.split('-').map(Number);
    const last = points[points.length - 1].periode;
    for (let guard = 0; guard < 240; guard++) {
      const k = y + '-' + String(m).padStart(2, '0');
      out.push(by[k] || { periode: k, n: 0, adoptes: 0, rejetes: 0, irrecevables: 0, autres: 0 });
      if (k === last) break;
      m++; if (m > 12) { m = 1; y++; }
    }
    return out;
  }
  function outcomeSeries(points) {
    return [
      { name: 'Adoptés', color: v('--series-1'), values: points.map(p => p.adoptes) },
      { name: 'Rejetés', color: v('--series-2'), values: points.map(p => p.rejetes) },
      { name: 'Irrecevables', color: v('--series-3'), values: points.map(p => p.irrecevables) },
      { name: 'Autres (tombés, retirés, en cours…)', color: v('--series-4'), values: points.map(p => p.autres) },
    ];
  }
  function statutParts(list) {
    const by = Object.fromEntries((list || []).map(k => [k.key, k.n]));
    return [
      { id: 'adopte', name: 'Adoptés', value: by.adopte || 0, color: v('--series-1') },
      { id: 'rejete', name: 'Rejetés', value: by.rejete || 0, color: v('--series-2') },
      { id: 'irrecevable', name: 'Irrecevables', value: by.irrecevable || 0, color: v('--series-3') },
      { id: 'tombe,non_soutenu', name: 'Tombés ou non soutenus', value: (by.tombe || 0) + (by.non_soutenu || 0), color: v('--series-4'), ink: '#0b0b0b' },
      { id: 'retire', name: 'Retirés', value: by.retire || 0, color: v('--series-5') },
      { id: 'en_cours', name: 'En cours d’examen', value: by.en_cours || 0, color: v('--series-6') },
    ];
  }

  window.legis = function () {
    return {
      section: 'legis',
      lv: 'synthese',
      lviews: [
        { id: 'synthese', label: 'Synthèse' }, { id: 'textes', label: 'Textes' }, { id: 'deputes', label: 'Députés' },
        { id: 'groupes', label: 'Groupes' }, { id: 'calendrier', label: 'Calendrier' }, { id: 'censures', label: 'Censures' }, { id: 'amendements', label: 'Amendements' },
        { id: 'lecture', label: 'Lecture du texte', hidden: true },
      ],
      STATUTS, OPERATIONS, TEXTE_STATUTS, GROUP_METRICS, DEPUTE_COLS,
      F: { period: 'all', from: '', to: '', groupe: [], auteur_type: '', lieu: '', operation: '', statut: '', q: '', texte: '', texteTitre: '', depute: '', deputeNom: '' },
      facets: { groupes: [], deputes: [], procedures: [], date_min: '', date_max: '' },
      lstatus: { counts: {}, import: {} },
      lloading: false, lerror: '',
      ov: null, grp: null, deps: null, temps: null, txts: null, amds: null,
      depP: null, depPid: null, txtD: null, txtDid: null,
      tableView: {},
      fOpen: false,
      grpMetric: 'taux_succes',
      ivpMap: {}, ivpD: null, ivpMethod: null,
      depSort: 'n', depOrder: 'desc', depPage: 0, depQ: '', depMin: 10,
      cens: null,
      txtQ: '', txtStatut: '', txtProc: '', txtVotes: false, txtSort: 'amendements', txtPage: 0,
      amdSort: 'recent', amdPage: 0, amdOpen: {},
      _reqSeq: 0,

      // ---------- lifecycle ----------
      async legisInit() {
        this.readLegisHash();
        window.addEventListener('hashchange', () => { if (this.readLegisHash()) this.loadLegis(); });
        window.addEventListener('scroll', () => this.lecScroll(), { passive: true });
        window.addEventListener('resize', () => { if (this.lv === 'lecture') this.lecLayout(); });
        await this.loadLegisStatus();
        try { this.facets = await this.getJSON('/api/legis/facets'); } catch (e) { }
        this.loadIVP();
        this.loadLegis();
        setInterval(() => { if (this.lstatus.import && this.lstatus.import.running) this.loadLegisStatus(); }, 3000);
        setInterval(() => this.loadLegisStatus(), 600000);
        const mq = window.matchMedia('(prefers-color-scheme: dark)');
        mq.addEventListener && mq.addEventListener('change', () => this.$nextTick(() => Charts.rerenderAll()));
      },
      async loadLegisStatus() {
        try { this.lstatus = await this.getJSON('/api/legis/status'); } catch (e) { }
      },
      onLegisImported() {
        this.loadLegisStatus();
        this.getJSON('/api/legis/facets').then(f => { this.facets = f; }).catch(() => { });
        this.loadIVP();
        this.ov = this.grp = this.deps = this.temps = this.txts = this.amds = null;
        this.loadLegis();
      },
      legisReady() { return (this.lstatus.counts || {}).amdts > 0; },

      // ---------- URL state ----------
      filterQS(skip) {
        const p = new URLSearchParams();
        const F = this.F, s = skip || [];
        const range = this.periodRange();
        if (range.from) p.set('from', range.from);
        if (range.to) p.set('to', range.to);
        if (F.groupe.length && !s.includes('groupe')) p.set('groupe', F.groupe.join(','));
        for (const k of ['auteur_type', 'lieu', 'operation', 'statut', 'q', 'texte', 'depute']) if (F[k] && !s.includes(k)) p.set(k, F[k]);
        return p;
      },
      hashFor(view) {
        if ((view || this.lv) === 'lecture') return this.lecHash();
        const p = this.filterQS();
        if (this.F.period !== 'all' && this.F.period !== 'custom') { p.delete('from'); p.delete('to'); p.set('periode', this.F.period); }
        if (this.F.texteTitre) p.set('tt', this.F.texteTitre);
        if (this.F.deputeNom) p.set('dn', this.F.deputeNom);
        const q = p.toString();
        return '#l/' + (view || this.lv) + (q ? '?' + q : '');
      },
      writeLegisHash() {
        const h = this.hashFor();
        if (location.hash !== h) history.replaceState(null, '', h);
      },
      readLegisHash() {
        const h = location.hash;
        if (!h.startsWith('#l/')) return false;
        const [path, qs] = h.slice(3).split('?');
        if (this.lviews.some(x => x.id === path)) this.lv = path;
        this.section = 'legis';
        if (path === 'lecture') {
          const before = this.lec.texte + '|' + this.lec.ref;
          this.readLecHash(qs);
          if (before !== this.lec.texte + '|' + this.lec.ref) this.lec.d = null;
          return true;
        }
        const p = new URLSearchParams(qs || '');
        const F = this.F;
        F.period = p.get('periode') || (p.get('from') || p.get('to') ? 'custom' : 'all');
        F.from = p.get('from') || ''; F.to = p.get('to') || '';
        F.groupe = (p.get('groupe') || '').split(',').filter(Boolean);
        for (const k of ['auteur_type', 'lieu', 'operation', 'statut', 'q', 'texte', 'depute']) F[k] = p.get(k) || '';
        F.texteTitre = p.get('tt') || ''; F.deputeNom = p.get('dn') || '';
        return true;
      },
      periodRange() {
        const F = this.F;
        const today = new Date().toISOString().slice(0, 10);
        switch (F.period) {
          case '2024': return { from: '2024-01-01', to: '2024-12-31' };
          case '2025': return { from: '2025-01-01', to: '2025-12-31' };
          case '2026': return { from: '2026-01-01', to: '2026-12-31' };
          case '12m': { const d = new Date(); d.setFullYear(d.getFullYear() - 1); return { from: d.toISOString().slice(0, 10), to: today }; }
          case '90j': { const d = new Date(); d.setDate(d.getDate() - 90); return { from: d.toISOString().slice(0, 10), to: today }; }
          case 'custom': return { from: F.from, to: F.to };
          default: return { from: '', to: '' };
        }
      },
      periodes() {
        const years = [];
        const a = (this.facets.date_min || '2024').slice(0, 4), b = (this.facets.date_max || '2026').slice(0, 4);
        for (let y = +a; y <= +b; y++) years.push({ id: String(y), label: String(y) });
        return [{ id: 'all', label: 'Toute la législature' }, ...years, { id: '12m', label: '12 derniers mois' }, { id: '90j', label: '90 derniers jours' }, { id: 'custom', label: 'Personnalisée' }];
      },

      // ---------- filter actions ----------
      setFilter(k, val) { this.F[k] = val; this.filtersChanged(); },
      toggleGroupe(id) {
        const i = this.F.groupe.indexOf(id);
        if (i >= 0) this.F.groupe.splice(i, 1); else this.F.groupe.push(id);
        this.filtersChanged();
      },
      clearFilter(k) {
        if (k === 'groupe') this.F.groupe = [];
        else if (k === 'period') { this.F.period = 'all'; this.F.from = this.F.to = ''; }
        else { this.F[k] = ''; if (k === 'texte') this.F.texteTitre = ''; if (k === 'depute') this.F.deputeNom = ''; }
        this.filtersChanged();
      },
      clearAllFilters() {
        Object.assign(this.F, { period: 'all', from: '', to: '', groupe: [], auteur_type: '', lieu: '', operation: '', statut: '', q: '', texte: '', texteTitre: '', depute: '', deputeNom: '' });
        this.filtersChanged();
      },
      activeFilters() {
        const F = this.F, out = [];
        const r = this.periodRange();
        if (F.period !== 'all') out.push({ k: 'period', label: F.period === 'custom' ? `Du ${this.fmtDate(r.from) || '…'} au ${this.fmtDate(r.to) || '…'}` : this.periodes().find(p => p.id === F.period)?.label });
        if (F.groupe.length) out.push({ k: 'groupe', label: 'Groupes : ' + F.groupe.join(', ') });
        if (F.depute) out.push({ k: 'depute', label: 'Député : ' + (F.deputeNom || F.depute) });
        if (F.texte) out.push({ k: 'texte', label: 'Texte : ' + (F.texteTitre || F.texte) });
        if (F.auteur_type) out.push({ k: 'auteur_type', label: 'Auteur : ' + F.auteur_type });
        if (F.lieu) out.push({ k: 'lieu', label: F.lieu === 'seance' ? 'En séance publique' : 'En commission' });
        if (F.operation) out.push({ k: 'operation', label: 'Opération : ' + this.opLabel(F.operation) });
        if (F.statut) out.push({ k: 'statut', label: 'Sort : ' + F.statut.split(',').map(s => this.statutLabel(s)).join(', ') });
        if (F.q) out.push({ k: 'q', label: 'Contient « ' + F.q + ' »' });
        return out;
      },
      filtersChanged() {
        this.depPage = 0; this.amdPage = 0; this.txtPage = 0;
        this.writeLegisHash();
        clearTimeout(this._ft);
        this._ft = setTimeout(() => this.loadLegis(), 120);
      },
      goLegis(view, patch) {
        if (patch) {
          for (const k in patch) this.F[k] = patch[k];
          this.depPage = 0; this.amdPage = 0;
        }
        this.section = 'legis';
        this.lv = view;
        this.depP = null; this.txtD = null;
        history.replaceState(null, '', this.hashFor(view));
        window.scrollTo({ top: 0 });
        this.loadLegis();
      },
      // From the live view, which only holds the latest dossiers.
      searchAllTextes(q) {
        this.txtQ = (q || '').trim(); this.txtStatut = ''; this.txtProc = ''; this.txtVotes = false; this.txtPage = 0;
        this.goLegis('textes', { period: 'all', from: '', to: '' });
      },
      drillGroupe(id) { this.F.groupe = [id]; this.goLegis('deputes'); },
      drillTexte(id, titre) { this.goLegis('amendements', { texte: id, texteTitre: titre || id }); },
      drillDepute(id, nom) { this.goLegis('amendements', { depute: String(id), deputeNom: nom || '' }); },
      drillMonth(p) {
        const [y, m] = p.split('-').map(Number);
        const last = new Date(Date.UTC(y, m, 0)).toISOString().slice(0, 10);
        this.goLegis('amendements', { period: 'custom', from: p + '-01', to: last });
      },
      drillDay(d) { this.goLegis('amendements', { period: 'custom', from: d, to: d }); },

      // ---------- data loading ----------
      async loadLegis() {
        if (this.section !== 'legis') return;
        if (!this.legisReady()) { await this.loadLegisStatus(); if (!this.legisReady()) return; }
        const seq = ++this._reqSeq;
        const qs = this.filterQS().toString();
        this.lloading = true; this.lerror = '';
        try {
          switch (this.lv) {
            case 'synthese': {
              const [ov, grp] = await Promise.all([this.getJSON('/api/legis/overview?' + qs), this.getJSON('/api/legis/groupes?' + qs)]);
              if (seq === this._reqSeq) { this.ov = ov; this.grp = grp; }
              break;
            }
            case 'groupes': {
              const grp = await this.getJSON('/api/legis/groupes?' + qs);
              if (seq === this._reqSeq) this.grp = grp;
              break;
            }
            case 'deputes': {
              // Groups are applied client-side: the scatter keeps every deputy
              // for context and highlights the selected groups.
              const q = this.filterQS(['depute', 'groupe']);
              q.set('limit', '700'); q.set('min', '1');
              const deps = await this.getJSON('/api/legis/deputes?' + q.toString());
              if (seq === this._reqSeq) this.deps = deps;
              if (this.F.depute) this.openDepute(this.F.depute);
              break;
            }
            case 'calendrier': {
              const t = await this.getJSON('/api/legis/temps?' + qs);
              if (seq === this._reqSeq) this.temps = t;
              break;
            }
            case 'textes': await this.loadTextes(seq); break;
            case 'lecture': if (!this.lec.d) await this.loadLecture(); break;
            case 'censures': {
              const c = await this.getJSON('/api/legis/censures');
              if (seq === this._reqSeq) this.cens = c;
              break;
            }
            case 'amendements': await this.loadAmendements(seq); break;
          }
        } catch (e) {
          if (seq === this._reqSeq) this.lerror = e.message;
        }
        if (seq === this._reqSeq) this.lloading = false;
      },
      async loadTextes(seq) {
        const p = new URLSearchParams();
        const r = this.periodRange();
        if (r.from) p.set('from', r.from);
        if (r.to) p.set('to', r.to);
        if (this.txtQ) p.set('q', this.txtQ);
        if (this.txtStatut) p.set('statut', this.txtStatut);
        if (this.txtProc) p.set('procedure', this.txtProc);
        if (this.txtVotes) p.set('votes', '1');
        p.set('sort', this.txtSort); p.set('limit', '40'); p.set('offset', String(this.txtPage * 40));
        const t = await this.getJSON('/api/legis/textes?' + p.toString());
        if (seq === undefined || seq === this._reqSeq) this.txts = t;
      },
      async loadAmendements(seq) {
        const p = this.filterQS();
        p.set('sort', this.amdSort); p.set('limit', '20'); p.set('offset', String(this.amdPage * 20));
        const a = await this.getJSON('/api/legis/amendements?' + p.toString());
        if (seq === undefined || seq === this._reqSeq) { this.amds = a; this.amdOpen = {}; }
      },
      // Indice de valeur parlementaire (whole legislature, filter-independent).
      async loadIVP() {
        try {
          const j = await this.getJSON('/api/v1/deputes?actifs=0');
          const m = {};
          for (const d of j.deputes || []) m[d.id.replace(/^PA/, '')] = { ivp: d.evaluable ? d.ivp : null, rang: d.rang };
          this.ivpMap = m;
        } catch (e) { }
      },
      async loadIVPMethod() {
        if (this.ivpMethod) return;
        try { this.ivpMethod = await this.getJSON('/api/v1/score/methode'); } catch (e) { }
      },
      ivpCompLabel(c) { return c.label + ' (' + Math.round(c.poids * 100) + ' %)'; },
      async openDepute(id) {
        this.depPid = String(id);
        this.ivpD = null;
        this.getJSON('/api/v1/deputes/PA' + encodeURIComponent(String(id).replace(/^PA/, ''))).then(d => { if (this.depPid === String(id)) this.ivpD = d; }).catch(() => { });
        try {
          const q = this.filterQS(['depute', 'groupe']);
          this.depP = await this.getJSON('/api/legis/deputes/' + encodeURIComponent(id) + '?' + q.toString());
          this.$nextTick(() => document.getElementById('dep-profile')?.scrollIntoView({ behavior: 'smooth', block: 'start' }));
        } catch (e) { this.lerror = e.message; }
      },
      closeDepute() { this.depP = null; this.depPid = null; if (this.F.depute) { this.F.depute = ''; this.F.deputeNom = ''; this.writeLegisHash(); } },
      async openTexte(id) {
        this.txtDid = id;
        try {
          this.txtD = await this.getJSON('/api/legis/textes/' + encodeURIComponent(id));
          this.$nextTick(() => document.getElementById('txt-detail')?.scrollIntoView({ behavior: 'smooth', block: 'start' }));
        } catch (e) { this.lerror = e.message; }
      },

      // ---------- derived data ----------
      groupInfo(abrev) { return (this.facets.groupes || []).find(g => g.abrev === abrev) || { abrev, couleur: v('--viz-dim'), libelle: abrev }; },
      groupColor(abrev) { return this.groupInfo(abrev).couleur || v('--viz-dim'); },
      statutLabel(s) { return (STATUTS.find(x => x.id === s) || {}).label || s; },
      opLabel(s) { return (OPERATIONS.find(x => x.id === s) || {}).label || s; },
      texteStatutLabel(s) { return (TEXTE_STATUTS.find(x => x.id === s) || {}).label || s; },
      texteStatutHint(t) {
        const st = TEXTE_STATUTS.find(x => x.id === t.statut);
        if (!st || !st.hint) return '';
        return st.hint + (t.date_maj ? ' (dernier acte le ' + this.fmtDate(t.date_maj) + ')' : '');
      },
      censureMarge(c) { return c.pour - c.requis; },
      grpSorted() {
        if (!this.grp) return [];
        const m = this.grpMetric;
        return raw(this.grp.groupes).slice().sort((a, b) => (b[m] || 0) - (a[m] || 0));
      },
      depRows() {
        if (!this.deps) return [];
        const q = normS(this.depQ).trim();
        const k = this.depSort, dir = this.depOrder === 'asc' ? 1 : -1;
        const iv = this.ivpMap;
        return raw(this.deps.deputes)
          .map(d => iv[d.id] ? Object.assign({}, d, { ivp: iv[d.id].ivp }) : d)
          .filter(d => d.n >= (this.depMin || 1) && (!q || normS(d.nom + ' ' + d.departement + ' ' + d.groupe).includes(q)) && (!this.F.groupe.length || this.F.groupe.includes(d.groupe)))
          .sort((a, b) => k === 'nom' ? dir * a.nom.localeCompare(b.nom, 'fr') : dir * ((a[k] || 0) - (b[k] || 0)) || b.n - a.n);
      },
      depPageRows() { return this.depRows().slice(this.depPage * 25, this.depPage * 25 + 25); },
      depSortBy(k) {
        if (this.depSort === k) this.depOrder = this.depOrder === 'asc' ? 'desc' : 'asc';
        else { this.depSort = k; this.depOrder = k === 'nom' ? 'asc' : 'desc'; }
        this.depPage = 0;
      },
      depMoy() {
        // Average of one deputy (per author) for comparison lines.
        if (!this.deps) return null;
        const m = this.deps.moyenne_deputes, a = this.deps.auteurs || 1;
        return { n: m.n / a, taux_adoption: m.taux_adoption, taux_succes: m.taux_succes, moy_mots_ajoutes: m.moy_mots_ajoutes };
      },

      // ---------- narrative (synthèse) ----------
      story() {
        const ov = this.ov, g = this.grp;
        if (!ov) return {};
        const m = ov.metrics, f = Charts.fmt;
        const mens = ov.mensuel || [];
        const peak = mens.reduce((a, b) => (b.n > (a?.n || 0) ? b : a), null);
        const r = this.periodRange();
        const debut = r.from ? this.fmtDate(r.from) : this.fmtDate(this.facets.date_min);
        const aut = Object.fromEntries((ov.par_auteur || []).map(x => [x.type, x]));
        const dep = aut['Député'] || {}, gov = aut['Gouvernement'] || {}, rap = aut['Rapporteur'] || {};
        const gs = g ? raw(g.groupes) : [];
        const byN = gs.slice().sort((a, b) => b.n - a.n);
        const bySucc = gs.filter(x => x.adoptes + x.rejetes >= 50).sort((a, b) => b.taux_succes - a.taux_succes);
        const ops = Object.fromEntries((ov.par_operation || []).map(x => [x.key, x.n]));
        const topTexte = (ov.top_textes || [])[0];
        const scope = this.activeFilters().filter(x => x.k !== 'period').map(x => x.label);
        return {
          scope: scope.length ? 'Sélection — ' + scope.join(' · ') : '',
          intro: `Depuis le ${debut}, ${f.int(m.n)} amendements ont été déposés sur ${f.int(m.textes)} textes. ${f.int(m.adoptes)} ont été adoptés : ${f.pct(m.taux_adoption)} des amendements déposés, mais ${f.pct(m.taux_succes)} de ceux qui ont été mis aux voix.`,
          rythme: peak ? `Le rythme est très irrégulier : ${monthLong(peak.periode)} concentre à lui seul ${f.int(peak.n)} amendements (${f.pct(peak.n / Math.max(1, m.n) * 100)} du total). Les pics correspondent aux grands textes budgétaires et sociaux examinés à l’automne.` : '',
          sort: `${f.int(m.irrecevables)} amendements (${f.pct(m.taux_irrecevabilite)}) ont été déclarés irrecevables avant tout débat, principalement au titre de l’article 40 (charge publique) ou comme « cavaliers ». ${f.int(m.tombes + m.non_soutenus)} sont tombés ou n’ont pas été défendus en séance.`,
          auteurs: dep.n ? `Les députés déposent ${f.pct(dep.n / m.n * 100)} des amendements, mais leur taux de succès n’est que de ${f.pct(dep.taux_succes)}. Les rapporteurs (${f.int(rap.n || 0)} amendements) réussissent dans ${f.pct(rap.taux_succes || 0)} des cas, et le Gouvernement (${f.int(gov.n || 0)}) dans ${f.pct(gov.taux_succes || 0)}.` : '',
          groupes: byN.length ? `${byN[0].abrev} est le groupe qui amende le plus (${f.int(byN[0].n)} amendements, ${f.dec(byN[0].amendements_par_depute)} par député auteur)${bySucc.length ? `, tandis que ${bySucc[0].abrev} affiche le meilleur taux de succès (${f.pct(bySucc[0].taux_succes)})` : ''}${bySucc.length > 1 ? ` et ${bySucc[bySucc.length - 1].abrev} le plus faible (${f.pct(bySucc[bySucc.length - 1].taux_succes)})` : ''}.` : '',
          ampleur: `Un amendement ajoute en moyenne ${f.dec(m.moy_mots_ajoutes)} mots et en retire ${f.dec(m.moy_mots_supprimes)}. Au total, les amendements adoptés ont inscrit ${f.int(m.mots_ajoutes_adoptes)} mots dans les textes et en ont retiré ${f.int(m.mots_supprimes_adoptes)} (hors suppressions d’articles entiers : ${f.int(m.suppressions_totales)} amendements visent à supprimer un article ou un alinéa complet). On compte ${f.int(ops.rapport || 0)} demandes de rapport au Gouvernement.`,
          textes: topTexte ? `« ${topTexte.titre} » est le texte le plus amendé (${f.int(topTexte.n)} amendements, ${f.pct(topTexte.taux_adoption)} adoptés).` : '',
        };
      },

      // ---------- charts ----------
      toggleTable(id) { this.tableView[id] = !this.tableView[id]; },
      drawChart(el, id) {
        const T = this.tableView[id];
        const F = Charts.fmt;
        let render;
        switch (id) {
          case 'ov-mensuel': {
            const d = this.ov && fillMonths(raw(this.ov.mensuel));
            if (!d) return;
            render = T ? () => Charts.table(el, { columns: [{ key: 'periode', label: 'Mois', format: monthLong }, { key: 'n', label: 'Déposés', align: 'right', format: F.int }, { key: 'adoptes', label: 'Adoptés', align: 'right', format: F.int }, { key: 'rejetes', label: 'Rejetés', align: 'right', format: F.int }, { key: 'irrecevables', label: 'Irrecevables', align: 'right', format: F.int }, { key: 'autres', label: 'Autres', align: 'right', format: F.int }], rows: d })
              : () => Charts.columns(el, { categories: d.map(p => p.periode), labels: d.map(p => monthLabel(p.periode)), series: outcomeSeries(d), stacked: true, height: 240, tipTitle: i => monthLong(d[i].periode), onClick: i => this.drillMonth(d[i].periode), ariaLabel: 'Amendements déposés par mois et par sort' });
            break;
          }
          case 'ov-sort': {
            const d = this.ov && raw(this.ov.par_statut);
            if (!d) return;
            const parts = statutParts(d);
            render = T ? () => Charts.table(el, { columns: [{ key: 'name', label: 'Sort' }, { key: 'value', label: 'Amendements', align: 'right', format: F.int }], rows: parts })
              : () => Charts.segbar(el, { parts, onClick: p => this.goLegis('amendements', { statut: p.id }) });
            break;
          }
          case 'ov-auteurs': {
            const d = this.ov && raw(this.ov.par_auteur);
            if (!d) return;
            render = T ? () => Charts.table(el, { columns: [{ key: 'type', label: 'Auteur' }, { key: 'n', label: 'Déposés', align: 'right', format: F.int }, { key: 'adoptes', label: 'Adoptés', align: 'right', format: F.int }, { key: 'taux_succes', label: 'Succès', align: 'right', format: F.pct }], rows: d })
              : () => Charts.hbars(el, { items: d.map(x => ({ label: x.type, value: x.taux_succes, sub: F.int(x.n) + ' déposés · ' + F.int(x.adoptes) + ' adoptés', type: x.type })), format: F.pct, max: 100, valueLabel: 'taux de succès', onClick: it => this.goLegis('amendements', { auteur_type: it.type }) });
            break;
          }
          case 'ov-groupes': case 'grp-rank': {
            const g = this.grp && this.grpSorted();
            if (!g) return;
            const metric = id === 'ov-groupes' ? GROUP_METRICS.find(x => x.id === 'taux_succes') : GROUP_METRICS.find(x => x.id === this.grpMetric);
            const sorted = id === 'ov-groupes' ? raw(this.grp.groupes).slice().sort((a, b) => b.n - a.n) : g;
            const key = id === 'ov-groupes' ? 'n' : metric.id;
            const ff = id === 'ov-groupes' ? F.int : F[metric.f];
            const sel = this.F.groupe;
            render = T ? () => Charts.table(el, { columns: [{ key: 'abrev', label: 'Groupe' }, { key: 'libelle', label: 'Nom' }, { key: key, label: id === 'ov-groupes' ? 'Déposés' : metric.label, align: 'right', format: ff }, { key: 'auteurs', label: 'Députés auteurs', align: 'right', format: F.int }], rows: sorted })
              : () => Charts.hbars(el, { items: sorted.map(x => ({ label: x.abrev, value: x[key] || 0, dot: x.couleur, sub: x.libelle + ' · ' + F.int(x.n) + ' amendements', id: x.abrev })), format: ff, labelWidth: 90, valueLabel: id === 'ov-groupes' ? 'amendements déposés' : metric.label, dim: it => sel.length && !sel.includes(it.id), onClick: it => this.drillGroupe(it.id) });
            break;
          }
          case 'ov-operations': {
            const d = this.ov && raw(this.ov.par_operation);
            if (!d) return;
            const rows = d.slice().sort((a, b) => b.n - a.n).map(x => ({ label: this.opLabel(x.key), value: x.n, id: x.key }));
            render = T ? () => Charts.table(el, { columns: [{ key: 'label', label: 'Opération' }, { key: 'value', label: 'Amendements', align: 'right', format: F.int }], rows })
              : () => Charts.hbars(el, { items: rows, labelWidth: 200, valueLabel: 'amendements', onClick: it => this.goLegis('amendements', { operation: it.id }) });
            break;
          }
          case 'ov-textes': {
            const d = this.ov && raw(this.ov.top_textes);
            if (!d) return;
            render = T ? () => Charts.table(el, { columns: [{ key: 'titre', label: 'Texte' }, { key: 'n', label: 'Amendements', align: 'right', format: F.int }, { key: 'adoptes', label: 'Adoptés', align: 'right', format: F.int }, { key: 'taux_adoption', label: 'Adoption', align: 'right', format: F.pct }], rows: d })
              : () => Charts.hbars(el, { items: d.map(x => ({ label: x.titre, value: x.n, sub: F.int(x.adoptes) + ' adoptés (' + F.pct(x.taux_adoption) + ')', id: x.id })), labelWidth: 320, valueLabel: 'amendements', onClick: it => this.drillTexte(it.id, it.label) });
            break;
          }
          case 'grp-multiples': {
            // handled per-card by drawMultiple
            return;
          }
          case 'dep-scatter': {
            const sel = this.F.groupe, q = normS(this.depQ).trim();
            const rows = this.deps && raw(this.deps.deputes).filter(d => d.n >= (this.depMin || 1));
            if (!rows) return;
            const pts = rows.filter(d => d.adoptes + d.rejetes >= 5).map(d => ({ x: d.n, y: d.taux_succes, label: d.nom + ' (' + d.groupe + ')', sub: F.int(d.adoptes) + ' adoptés / ' + F.int(d.adoptes + d.rejetes) + ' mis aux voix', highlight: (sel.length && sel.includes(d.groupe)) || (q && normS(d.nom).includes(q)), id: d.id, d }));
            const hiLabel = sel.length ? 'Groupe(s) ' + sel.join(', ') : (q ? 'Recherche « ' + this.depQ + ' »' : '');
            const tops = pts.slice().sort((a, b) => b.x - a.x).slice(0, 3);
            render = T ? () => Charts.table(el, { columns: [{ key: 'label', label: 'Député' }, { key: 'x', label: 'Déposés', align: 'right', format: F.int }, { key: 'y', label: 'Succès', align: 'right', format: F.pct }], rows: pts })
              : () => Charts.scatter(el, { points: pts, xLog: true, xLabel: 'Amendements déposés (échelle log)', yLabel: 'Taux de succès (%)', yFormat: F.pct, yMax: 100, height: 320, highlightLabel: hiLabel, labelPoints: tops, onClick: p => this.openDepute(p.id) });
            break;
          }
          case 'dp-compare': {
            const P = this.depP && raw(this.depP);
            if (!P) return;
            const m = P.metrics, g = P.groupe, a = P.assemblee;
            const perDep = (x, n) => n ? x / n : 0;
            const rows = [
              { label: 'Amendements déposés', values: [m.n, perDep(g.metrics.n, g.auteurs), perDep(a.metrics.n, a.auteurs)], format: F.dec },
              { label: 'Taux d’adoption', values: [m.taux_adoption, g.metrics.taux_adoption, a.metrics.taux_adoption], format: F.pct },
              { label: 'Taux de succès', values: [m.taux_succes, g.metrics.taux_succes, a.metrics.taux_succes], format: F.pct },
              { label: 'Mots ajoutés / amdt', values: [m.moy_mots_ajoutes, g.metrics.moy_mots_ajoutes, a.metrics.moy_mots_ajoutes], format: F.dec },
              { label: 'Mots supprimés / amdt', values: [m.moy_mots_supprimes, g.metrics.moy_mots_supprimes, a.metrics.moy_mots_supprimes], format: F.dec },
              { label: 'Cosignataires / amdt', values: [m.moy_cosignataires, g.metrics.moy_cosignataires, a.metrics.moy_cosignataires], format: F.dec },
              { label: 'Taux d’irrecevabilité', values: [m.taux_irrecevabilite, g.metrics.taux_irrecevabilite, a.metrics.taux_irrecevabilite], format: F.pct },
            ];
            const series = [{ name: P.depute.nom, color: v('--series-1') }, { name: 'Député moyen ' + (P.depute.groupe || 'du groupe'), color: v('--series-2') }, { name: 'Député moyen de l’Assemblée', color: v('--series-3') }];
            render = T ? () => Charts.table(el, { columns: [{ key: 'label', label: 'Indicateur' }, ...series.map((s, i) => ({ key: 'v' + i, label: s.name, align: 'right' }))], rows: rows.map(r => ({ label: r.label, v0: r.format(r.values[0]), v1: r.format(r.values[1]), v2: r.format(r.values[2]) })) })
              : () => Charts.dots(el, { rows, series, ariaLabel: 'Comparaison du député avec la moyenne de son groupe et de l’Assemblée' });
            break;
          }
          case 'dp-mensuel': {
            const d = this.depP && fillMonths(raw(this.depP.mensuel));
            if (!d) return;
            render = T ? () => Charts.table(el, { columns: [{ key: 'periode', label: 'Mois', format: monthLong }, { key: 'n', label: 'Déposés', align: 'right' }, { key: 'adoptes', label: 'Adoptés', align: 'right' }, { key: 'rejetes', label: 'Rejetés', align: 'right' }, { key: 'irrecevables', label: 'Irrecevables', align: 'right' }], rows: d })
              : () => Charts.columns(el, { categories: d.map(p => p.periode), labels: d.map(p => monthLabel(p.periode)), series: outcomeSeries(d), stacked: true, height: 200, tipTitle: i => monthLong(d[i].periode) });
            break;
          }
          case 'dp-sort': {
            const d = this.depP && raw(this.depP.par_statut);
            if (!d) return;
            const parts = statutParts(d);
            render = T ? () => Charts.table(el, { columns: [{ key: 'name', label: 'Sort' }, { key: 'value', label: 'Amendements', align: 'right' }], rows: parts }) : () => Charts.segbar(el, { parts });
            break;
          }
          case 'dp-ops': {
            const d = this.depP && raw(this.depP.par_operation);
            if (!d) return;
            const rows = d.slice().sort((a, b) => b.n - a.n).map(x => ({ label: this.opLabel(x.key), value: x.n }));
            render = T ? () => Charts.table(el, { columns: [{ key: 'label', label: 'Opération' }, { key: 'value', label: 'Amendements', align: 'right' }], rows }) : () => Charts.hbars(el, { items: rows, labelWidth: 190 });
            break;
          }
          case 'dp-textes': {
            const d = this.depP && raw(this.depP.textes);
            if (!d) return;
            render = T ? () => Charts.table(el, { columns: [{ key: 'titre', label: 'Texte' }, { key: 'n', label: 'Amendements', align: 'right' }, { key: 'adoptes', label: 'Adoptés', align: 'right' }], rows: d })
              : () => Charts.hbars(el, { items: d.map(x => ({ label: x.titre, value: x.n, sub: x.adoptes + ' adoptés', id: x.id })), labelWidth: 300, onClick: it => this.goLegis('amendements', { texte: it.id, texteTitre: it.label, depute: String(this.depP.depute.id), deputeNom: this.depP.depute.nom }) });
            break;
          }
          case 'cal-jours': {
            const d = this.temps && raw(this.temps.quotidien);
            if (!d) return;
            const vals = Object.fromEntries(d.map(p => [p.periode, p.n]));
            const r = this.periodRange();
            render = T ? () => Charts.table(el, { columns: [{ key: 'periode', label: 'Jour', format: x => this.fmtDate(x) }, { key: 'n', label: 'Déposés', align: 'right' }, { key: 'adoptes', label: 'Adoptés', align: 'right' }], rows: d.slice().reverse() })
              : () => Charts.calendar(el, { values: vals, from: r.from || (d[0] && d[0].periode), to: r.to && r.to < new Date().toISOString().slice(0, 10) ? r.to : (d[d.length - 1] && d[d.length - 1].periode), onClick: day => this.drillDay(day), label: 'amendements déposés' });
            break;
          }
          case 'cal-semaine': {
            const d = this.temps && raw(this.temps.jour_semaine);
            if (!d) return;
            const order = ['1', '2', '3', '4', '5', '6', '0'];
            const by = Object.fromEntries(d.map(x => [x.key, x.n]));
            const rows = order.map(k => ({ jour: JOURS[+k], n: by[k] || 0 }));
            render = T ? () => Charts.table(el, { columns: [{ key: 'jour', label: 'Jour' }, { key: 'n', label: 'Déposés', align: 'right', format: F.int }], rows })
              : () => Charts.columns(el, { categories: rows.map(r => r.jour), labels: rows.map(r => r.jour.slice(0, 3) + '.'), series: [{ name: 'Amendements déposés', color: v('--series-1'), values: rows.map(r => r.n) }], height: 180 });
            break;
          }
          case 'cal-mois': {
            const d = this.temps && raw(this.temps.mois_annee);
            if (!d) return;
            const years = [...new Set(Object.values(d).flatMap(o => Object.keys(o)))].sort();
            const months = ['01', '02', '03', '04', '05', '06', '07', '08', '09', '10', '11', '12'];
            const colors = ['--series-1', '--series-2', '--series-3'].map(v);
            const yrs = years.slice(-3);
            const series = yrs.map((y, i) => ({ name: y, color: colors[i], values: months.map(m => (d[m] || {})[y] || 0) }));
            render = T ? () => Charts.table(el, { columns: [{ key: 'mois', label: 'Mois' }, ...yrs.map(y => ({ key: y, label: y, align: 'right', format: F.int }))], rows: months.map((m, i) => Object.assign({ mois: MOIS_LONG[i] }, Object.fromEntries(yrs.map(y => [y, (d[m] || {})[y] || 0])))) })
              : () => Charts.columns(el, { categories: MOIS_LONG, labels: MOIS, series, height: 220 });
            break;
          }
          case 'cal-heures': {
            const h0 = this.temps && raw(this.temps.heures_decision);
            if (!h0) return;
            const byH = Object.fromEntries(h0.map(x => [x.heure, x]));
            const d = Array.from({ length: 24 }, (_, i) => { const k = String(i).padStart(2, '0'); return byH[k] || { heure: k, adoptes: 0, rejetes: 0, autres: 0 }; });
            render = T ? () => Charts.table(el, { columns: [{ key: 'heure', label: 'Heure' }, { key: 'adoptes', label: 'Adoptés', align: 'right', format: F.int }, { key: 'rejetes', label: 'Rejetés', align: 'right', format: F.int }, { key: 'autres', label: 'Autres sorts', align: 'right', format: F.int }], rows: d })
              : () => Charts.columns(el, { categories: d.map(x => x.heure), labels: d.map(x => x.heure + 'h'), stacked: true, series: [{ name: 'Adoptés', color: v('--series-1'), values: d.map(x => x.adoptes) }, { name: 'Rejetés', color: v('--series-2'), values: d.map(x => x.rejetes) }, { name: 'Autres sorts', color: v('--series-4'), values: d.map(x => x.autres) }], height: 200, tipTitle: i => 'Entre ' + d[i].heure + 'h et ' + d[i].heure + 'h59', xLabelEvery: 2 });
            break;
          }
          case 'td-groupes': {
            const d = this.txtD && raw(this.txtD.par_groupe);
            if (!d) return;
            render = T ? () => Charts.table(el, { columns: [{ key: 'groupe', label: 'Auteur' }, { key: 'n', label: 'Déposés', align: 'right' }, { key: 'adoptes', label: 'Adoptés', align: 'right' }, { key: 'rejetes', label: 'Rejetés', align: 'right' }, { key: 'irrecevables', label: 'Irrecevables', align: 'right' }], rows: d })
              : () => Charts.hbars(el, { items: d.map(x => ({ label: x.groupe, value: x.n, dot: x.couleur || null, sub: x.adoptes + ' adoptés · ' + x.rejetes + ' rejetés' })), labelWidth: 110 });
            break;
          }
          case 'td-articles': {
            const d = this.txtD && raw(this.txtD.articles);
            if (!d) return;
            render = T ? () => Charts.table(el, { columns: [{ key: 'key', label: 'Article' }, { key: 'n', label: 'Amendements', align: 'right' }], rows: d })
              : () => Charts.hbars(el, { items: d.map(x => ({ label: x.key, value: x.n })), labelWidth: 160 });
            break;
          }
          default: return;
        }
        Charts.render(el, render);
      },
      drawMultiple(el, abrev) {
        const g = this.grp && raw(this.grp);
        if (!g) return;
        const months = fillMonths(Object.keys(g.mensuel).sort().map(periode => ({ periode }))).map(p => p.periode);
        const max = Math.max(1, ...months.flatMap(m => Object.values(g.mensuel[m] || {})));
        const vals = months.map(m => (g.mensuel[m] || {})[abrev] || 0);
        Charts.render(el, () => Charts.line(el, { categories: months, labels: months.map(monthLong), series: [{ name: abrev, color: v('--series-1'), values: vals }], height: 70, axis: false, area: true, max, endDot: false, ariaLabel: 'Amendements déposés par mois — ' + abrev }));
      },
      opMix(abrev) {
        const o = this.grp && this.grp.operations[abrev];
        if (!o) return [];
        const tot = Object.values(o).reduce((a, b) => a + b, 0) || 1;
        return OPERATIONS.filter(x => x.id !== 'autre').map(x => ({ id: x.id, pct: (o[x.id] || 0) / tot * 100, n: o[x.id] || 0 }));
      },
      crossCell(a, b) {
        const c = this.grp && this.grp.cosignatures_croisees[a];
        return (c && c[b]) || 0;
      },
      crossMax() {
        if (!this.grp) return 1;
        return Math.max(1, ...Object.values(this.grp.cosignatures_croisees).flatMap(o => Object.values(o)));
      },
      heatStyle(value, max) {
        if (!value) return '';
        const lv = Math.min(4, Math.floor(Math.sqrt(value / max) * 5));
        const ramp = ['--seq-100', '--seq-250', '--seq-400', '--seq-550', '--seq-700'][lv];
        // Label inside a fill: white on dark steps, near-black on light ones (both themes).
        return `background:var(${ramp});color:${lv >= 2 ? '#ffffff' : '#0b0b0b'}`;
      },
      heatPctStyle(p) { return this.heatStyle(p, 60); },

      // ---------- helpers ----------
      fmtDate(d) { if (!d) return ''; const x = new Date(d.slice(0, 10) + 'T12:00:00Z'); return isNaN(x) ? d : x.toLocaleDateString('fr-FR', { day: 'numeric', month: 'long', year: 'numeric' }); },
      fmtN(n) { return Charts.fmt.int(n); },
      fmtP(n) { return Charts.fmt.pct(n); },
      fmtD(n) { return Charts.fmt.dec(n); },
      fmtE(n) { return Charts.fmt.eur(n); },
      fmtMetric(val, f) { return Charts.fmt[f](val); },
      depURL(uid) { return 'https://www.assemblee-nationale.fr/dyn/deputes/' + encodeURIComponent(uid); },
      amdDiff(a) {
        if (!a.avant && !a.apres) return [];
        if (!a.avant || !a.apres || !window.wordDiff) {
          return [a.avant ? { t: 'del', v: a.avant } : null, a.apres ? { t: 'add', v: a.apres } : null].filter(Boolean);
        }
        const ops = window.wordDiff(a.avant, a.apres);
        // A word diff only helps when both fragments share wording; otherwise
        // show the replacement as a whole: « avant » → « après ».
        const words = t => (t.match(/[\p{L}\p{N}]+/gu) || []).length;
        const same = ops.filter(o => o.t === 'eq').reduce((n, o) => n + words(o.v), 0);
        if (same / Math.max(1, words(a.avant), words(a.apres)) < 0.3) {
          return [{ t: 'del', v: a.avant }, { t: 'eq', v: '  →  ' }, { t: 'add', v: a.apres }];
        }
        return ops;
      },
      importLabel() {
        const im = this.lstatus.import || {};
        if (!im.running) return '';
        return (im.phase || 'Import') + (im.total ? ` — ${this.fmtN(im.done)} / ${this.fmtN(im.total)}` : '');
      },
      // Discreet footer: tells a frozen source from a failing sync.
      sourceNote() {
        const s = this.lstatus.sources, f = s && s.fichiers;
        if (!f || !f.dossiers || !f.dossiers.date) return null;
        const at = d => new Date(d).toLocaleString('fr-FR', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
        const days = d => Math.floor((Date.now() - new Date(d)) / 864e5);
        const names = { dossiers: 'dossiers', amendements: 'amendements', scrutins: 'votes', amo: 'députés' };
        const keys = Object.keys(names).filter(k => f[k] && f[k].date);
        const files = 'Fichiers publiés par l’Assemblée : ' + keys.map(k => names[k] + ' ' + at(f[k].date)).join(' · ');
        // Checked every 6 h: beyond 13 h, two checks in a row have failed.
        const late = keys.filter(k => !f[k].verifie || Date.now() - new Date(f[k].verifie) > 13 * 36e5);
        const old = keys.filter(k => days(f[k].date) >= 3);
        const list = ks => ks.map(k => names[k]).join(', ');
        let verdict = 'Synchronisation à jour.';
        if (late.length) verdict = 'Problème côté application : vérification impossible (' + list(late) + ').';
        else if (old.length) verdict = 'Côté Assemblée : pas de mise à jour depuis ' + Math.max(...old.map(k => days(f[k].date))) + ' jours (' + list(old) + ').';
        const checks = keys.map(k => f[k].verifie).filter(Boolean).sort();
        const site = s.site || {};
        const extra = [
          checks.length ? 'Vérifiés le ' + at(checks[0]) : '',
          site.textes ? this.fmtN(site.textes) + ' texte(s) récents repris du site, sans leurs amendements' : '',
          site.erreur ? 'lecture du site en échec : ' + site.erreur : '',
        ].filter(Boolean).join(' · ');
        return { verdict, files, extra };
      },
      async triggerImport() {
        try { await this.getJSON('/api/legis/import', { method: 'POST' }); } catch (e) { this.lerror = e.message; }
        this.loadLegisStatus();
      },
    };
  };
})();
