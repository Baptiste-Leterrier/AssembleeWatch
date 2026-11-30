// Lecture d'un texte amendé : le texte complet, chaque amendement placé sous
// l'alinéa qu'il modifie avec la modification affichée comme un diff, une
// barre de repérage des amendements et des filtres (sort, groupe, député).
(function () {
  const STATUT_ORDER = ['adopte', 'en_cours', 'rejete', 'tombe', 'non_soutenu', 'retire', 'irrecevable'];
  const STATUT_COLOR = {
    adopte: 'var(--accent)', rejete: 'var(--danger)', en_cours: 'var(--info)',
  };
  const VISIBLE = 3; // cards shown per thread before "afficher les autres"

  window.lecture = function () {
    return {
      lec: { texte: '', ref: '', focus: '', statut: [], groupe: [], depute: '', lieu: '', compact: false, d: null, loading: false, err: '', more: {}, open: {} },
      lecBlocks: [],
      lecMarks: [],
      lecView: { top: 0, h: 0 },
      lecCtx: {},
      _lecSeq: 0,

      // ---------- navigation ----------
      goLecture(texte, ref, uid) {
        Object.assign(this.lec, { texte: texte || '', ref: ref || '', focus: uid || '', statut: [], groupe: [], depute: '', lieu: '', more: {}, open: {} });
        this.section = 'legis';
        this.lv = 'lecture';
        this.depP = null; this.txtD = null;
        history.replaceState(null, '', this.lecHash());
        window.scrollTo({ top: 0 });
        this.loadLecture();
      },
      lecHash() {
        const p = new URLSearchParams();
        const L = this.lec;
        if (L.texte) p.set('texte', L.texte);
        if (L.ref) p.set('ref', L.ref);
        if (L.focus) p.set('a', L.focus);
        if (L.statut.length) p.set('statut', L.statut.join(','));
        if (L.groupe.length) p.set('groupe', L.groupe.join(','));
        if (L.depute) p.set('depute', L.depute);
        if (L.lieu) p.set('lieu', L.lieu);
        return '#l/lecture?' + p.toString();
      },
      readLecHash(qs) {
        const p = new URLSearchParams(qs || '');
        Object.assign(this.lec, {
          texte: p.get('texte') || '', ref: p.get('ref') || '', focus: p.get('a') || '',
          statut: (p.get('statut') || '').split(',').filter(Boolean), groupe: (p.get('groupe') || '').split(',').filter(Boolean),
          depute: p.get('depute') || '', lieu: p.get('lieu') || '',
        });
      },
      lecSetRef(ref) { this.lec.ref = ref; this.lec.focus = ''; this.lec.more = {}; this.lecReload(); },
      lecToggle(kind, v) {
        const l = this.lec[kind];
        const i = l.indexOf(v);
        if (i >= 0) l.splice(i, 1); else l.push(v);
        this.lecReload();
      },
      lecClear() { Object.assign(this.lec, { statut: [], groupe: [], depute: '', lieu: '' }); this.lecReload(); },
      lecReload() { history.replaceState(null, '', this.lecHash()); this.loadLecture(); },
      lecFiltered() { const L = this.lec; return L.statut.length || L.groupe.length || L.depute || L.lieu; },

      // ---------- data ----------
      async loadLecture() {
        const L = this.lec;
        if (!L.texte && !L.ref) { L.err = 'Aucun texte choisi.'; return; }
        const seq = ++this._lecSeq;
        L.loading = true; L.err = '';
        const p = new URLSearchParams();
        if (L.texte) p.set('texte', L.texte);
        if (L.ref) p.set('ref', L.ref);
        if (L.statut.length) p.set('statut', L.statut.join(','));
        if (L.groupe.length) p.set('groupe', L.groupe.join(','));
        if (L.depute) p.set('depute', L.depute);
        if (L.lieu) p.set('lieu', L.lieu);
        try {
          const d = await this.getJSON('/api/legis/lecture?' + p.toString());
          if (seq !== this._lecSeq) return;
          L.d = d;
          L.texte = d.texte.id; L.ref = d.ref;
          history.replaceState(null, '', this.lecHash());
          this.lecBlocks = this.lecBuild(d);
        } catch (e) {
          if (seq === this._lecSeq) L.err = e.message;
        }
        if (seq !== this._lecSeq) return;
        L.loading = false;
        this.$nextTick(() => {
          this.lecLayout();
          if (L.focus) {
            const el = document.getElementById('am-' + L.focus);
            if (el) {
              el.scrollIntoView({ block: 'center' });
              el.classList.add('flash');
              setTimeout(() => el.classList.remove('flash'), 2400);
            }
          }
        });
      },

      // Flat list of blocks: headings, article titles, alinéas and the
      // threads of amendments placed under them.
      lecBuild(d) {
        const blocks = [];
        const am = d.amendements || [];
        const at = {}, artLevel = {}, before = {}, after = {}, loose = [];
        const doc = d.doc && d.doc.articles && d.doc.articles.length ? d.doc : null;
        const keys = new Set(doc ? doc.articles.map(a => a.cle) : []);
        for (const a of am) {
          if (!doc || !a.cle || !keys.has(a.cle)) { loose.push(a); continue; }
          if (a.article_add) {
            const side = a.article_pos === 'AV' ? before : after;
            (side[a.cle] = side[a.cle] || []).push(a);
          } else if (!a.ancre) {
            (artLevel[a.cle] = artLevel[a.cle] || []).push(a);
          } else {
            const k = a.cle + '|' + a.ancre;
            (at[k] = at[k] || []).push(a);
          }
        }
        const thread = (id, label, list) => {
          if (!list || !list.length) return;
          if (this.lec.focus && list.findIndex(a => a.uid === this.lec.focus) >= VISIBLE) this.lec.more[id] = true;
          blocks.push({ k: 'thread', id, label, list, color: this.lecColor(list) });
        };
        if (doc) {
          for (const art of doc.articles) {
            for (const h of art.entetes || []) blocks.push({ k: 'head', id: 'h' + blocks.length, texte: h });
            thread('av-' + art.cle, 'Articles additionnels avant l’' + art.titre.toLowerCase(), before[art.cle]);
            const lvl = artLevel[art.cle] || [];
            blocks.push({ k: 'art', id: 'art-' + art.cle, titre: art.titre, objet: art.objet, n: am.filter(a => a.cle === art.cle && !a.article_add).length, color: this.lecColor(lvl) });
            thread('t-' + art.cle, 'Sur l’ensemble de l’article', lvl);
            let lastN = 0;
            for (const al of art.alineas) {
              const list = al.n ? at[art.cle + '|' + al.n] : null;
              blocks.push({ k: 'al', id: 'al-' + art.cle + '-' + (al.n || 'x' + blocks.length), n: al.n, texte: al.texte, titre: al.titre, cnt: list ? list.length : 0, color: this.lecColor(list) });
              if (al.n) { thread('t-' + art.cle + '-' + al.n, '', list); lastN = al.n; }
            }
            // anchors past the last alinéa (pointer beyond the text)
            for (const k of Object.keys(at)) {
              const [c, n] = k.split('|');
              if (c === art.cle && +n > lastN) thread('t-' + k, 'Alinéa ' + n + ' (au-delà du texte publié)', at[k]);
            }
            thread('ap-' + art.cle, 'Articles additionnels après l’' + art.titre.toLowerCase(), after[art.cle]);
          }
        }
        if (loose.length) {
          if (doc) blocks.push({ k: 'sect', id: 'sect-loose', texte: 'Amendements non placés dans le texte', sub: 'Article absent de cette version (titre du texte, états législatifs, article supprimé…) ou dispositif sur une autre division.' });
          const groups = new Map();
          for (const a of loose) {
            const key = a.article || 'Sans article';
            if (!groups.has(key)) groups.set(key, []);
            groups.get(key).push(a);
          }
          for (const [label, list] of groups) {
            blocks.push({ k: 'art', id: 'loose-' + label, titre: label, n: list.length, color: this.lecColor(list) });
            thread('tl-' + label, '', list);
          }
        }
        return blocks;
      },
      lecColor(list) {
        if (!list || !list.length) return '';
        for (const s of STATUT_ORDER) if (list.some(a => a.statut === s)) return STATUT_COLOR[s] || 'var(--viz-dim)';
        return 'var(--viz-dim)';
      },
      lecStatutColor(s) { return STATUT_COLOR[s] || 'var(--viz-dim)'; },
      lecVisible(b) { return this.lec.more[b.id] ? b.list : b.list.slice(0, VISIBLE); },
      lecDiffLabel(d) {
        switch (d.type) {
          case 'modif': return 'Alinéa ' + d.alinea;
          case 'suppr': return 'Alinéa ' + d.alinea + ' supprimé';
          case 'ajout': return d.alinea ? 'Nouvel alinéa après l’alinéa ' + d.alinea : 'Nouvel alinéa en tête';
          case 'article_suppr': return 'Suppression de l’article';
          case 'article_reecrit': return 'Nouvelle rédaction de l’article';
          case 'article_ajout': return 'Article additionnel';
        }
        return d.type;
      },
      lecEtatNote(a) {
        if (!a.dispositif) return 'Dispositif non publié (amendement irrecevable ou retiré avant publication).';
        switch (a.etat) {
          case 'partiel': return 'Une partie du dispositif n’a pas pu être placée dans le texte. Dispositif complet :';
          case 'non': return 'Modification non reconstituée automatiquement (tableau, référence à une autre division ou rédaction inhabituelle). Dispositif :';
          case 'sans_texte': return 'Texte complet non disponible pour cette version. Dispositif :';
        }
        return '';
      },
      lecThreadTitle(b) {
        if (b.label) return b.label + ' · ' + b.list.length + ' amendement' + (b.list.length > 1 ? 's' : '');
        return b.list.length > 1 ? b.list.length + ' amendements sur cet alinéa' : '';
      },

      // ---------- repérage (minimap) ----------
      lecLayout() {
        const box = document.getElementById('lec-text');
        if (!box) return;
        const H = box.scrollHeight || 1;
        const marks = [];
        for (const b of this.lecBlocks) {
          if (b.k === 'art' && !b.id.startsWith('loose-')) {
            const el = document.getElementById(b.id);
            if (el) marks.push({ id: b.id, top: el.offsetTop / H * 100, art: true, title: b.titre });
          }
          if (b.k !== 'thread') continue;
          const el = document.getElementById(b.id);
          if (!el) continue;
          const anchor = el.previousElementSibling || el;
          const adopted = b.list.filter(a => a.statut === 'adopte').length;
          marks.push({
            id: b.id, top: anchor.offsetTop / H * 100, color: b.color, w: Math.min(100, 35 + b.list.length * 13),
            title: (b.label || 'Alinéa') + ' : ' + b.list.length + ' amendement(s)' + (adopted ? ', dont ' + adopted + ' adopté(s)' : ''),
          });
        }
        this.lecMarks = marks;
        this.lecScroll();
      },
      lecScroll() {
        const box = document.getElementById('lec-text');
        if (!box || this.lv !== 'lecture') return;
        const r = box.getBoundingClientRect();
        const H = box.scrollHeight || 1;
        const top = Math.max(0, -r.top) / H * 100;
        const h = Math.min(100 - top, window.innerHeight / H * 100);
        this.lecView = { top, h: Math.max(h, 1) };
      },
      lecJumpTo(ev) {
        const map = ev.currentTarget.getBoundingClientRect();
        const f = (ev.clientY - map.top) / map.height;
        const box = document.getElementById('lec-text');
        if (!box) return;
        const y = box.getBoundingClientRect().top + window.scrollY + f * box.scrollHeight - window.innerHeight / 3;
        window.scrollTo({ top: Math.max(0, y), behavior: 'smooth' });
      },
      lecGo(id) {
        const el = document.getElementById(id);
        if (el) el.scrollIntoView({ block: 'center', behavior: 'smooth' });
      },

      // ---------- contexte sur une carte d'amendement ----------
      async amdContext(a) {
        if (this.lecCtx[a.uid]) { delete this.lecCtx[a.uid]; this.lecCtx = { ...this.lecCtx }; return; }
        this.lecCtx = { ...this.lecCtx, [a.uid]: { loading: true } };
        try {
          const c = await this.getJSON('/api/legis/lecture/amendement?uid=' + encodeURIComponent(a.uid));
          this.lecCtx = { ...this.lecCtx, [a.uid]: c };
        } catch (e) {
          this.lecCtx = { ...this.lecCtx, [a.uid]: { erreur: e.message } };
        }
      },
      // the alinéas of the context, each with its diff when changed
      ctxRows(c) {
        const rows = [];
        const byN = {};
        for (const d of c.diffs || []) if (d.type === 'modif' || d.type === 'suppr') byN[d.alinea] = d;
        for (const al of c.contexte || []) {
          rows.push({ n: al.n, texte: al.texte, diff: byN[al.n] || null });
          for (const d of c.diffs || []) if (d.type === 'ajout' && d.alinea === al.n) rows.push({ n: 0, ajout: d.lignes });
        }
        return rows;
      },
      ctxArticleDiffs(c) { return (c.diffs || []).filter(d => d.type.startsWith('article_') || (d.type === 'ajout' && !(c.contexte || []).some(al => al.n === d.alinea))); },
    };
  };
})();
