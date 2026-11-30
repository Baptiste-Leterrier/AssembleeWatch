// Suivis & notifications — Alpine mixin merged into app().
// Follows live on the server; each change detected after an import or a live
// poll arrives as an SSE "follow" event, shown as a toast and in the bell panel.
(function () {
  'use strict';
  const KIND_LABELS = {
    amendement: 'Amendement', texte: 'Texte', depute: 'Député', groupe: 'Groupe', dossier: 'En direct',
  };
  const key = (kind, ref) => kind + ':' + ref;

  window.follows = function () {
    return {
      followSet: {},
      followList: [],
      notifs: [],
      unread: 0,
      panelOpen: false,
      panelTab: 'notifs',
      toasts: [],
      followBusy: {},
      followError: '',
      KIND_LABELS,

      followsInit() {
        this.loadFollows();
        this.loadNotifs();
        this.$watch('unread', n => {
          const base = document.title.replace(/^\(\d+\) /, '');
          document.title = n > 0 ? '(' + n + ') ' + base : base;
        });
      },
      async loadFollows() {
        try {
          const j = await this.getJSON('/api/follows');
          this.followList = j.follows || [];
          const set = {};
          for (const f of this.followList) set[key(f.kind, f.ref)] = true;
          this.followSet = set;
        } catch (e) { }
      },
      async loadNotifs() {
        try {
          const j = await this.getJSON('/api/notifications?limit=100');
          this.notifs = j.notifications || [];
          this.unread = j.unread || 0;
        } catch (e) { }
      },
      isFollowed(kind, ref) { return !!this.followSet[key(kind, String(ref))]; },
      async toggleFollow(kind, ref) {
        ref = String(ref);
        const k = key(kind, ref);
        if (this.followBusy[k]) return;
        this.followBusy[k] = true;
        this.followError = '';
        const was = !!this.followSet[k];
        this.followSet = { ...this.followSet, [k]: !was };
        try {
          await this.getJSON('/api/follows/' + encodeURIComponent(kind) + '/' + encodeURIComponent(ref), { method: was ? 'DELETE' : 'PUT' });
          await this.loadFollows();
        } catch (e) {
          this.followSet = { ...this.followSet, [k]: was };
          this.followError = 'Suivi impossible : ' + e.message;
          this.toast({ title: this.followError, error: true });
        } finally {
          this.followBusy[k] = false;
        }
      },
      followLabel(kind, ref) { return this.isFollowed(kind, ref) ? 'Suivi' : 'Suivre'; },
      followAria(kind, ref, name) {
        return (this.isFollowed(kind, ref) ? 'Ne plus suivre ' : 'Suivre ') + (name || '') + ' (notifications en cas de changement)';
      },

      // SSE "follow" event.
      onFollowEvent(data) {
        let n;
        try { n = JSON.parse(data); } catch (e) { return; }
        if (!n || !n.id || this.notifs.some(x => x.id === n.id)) return;
        n.read = false;
        this.notifs = [n, ...this.notifs].slice(0, 100);
        this.unread++;
        const f = this.followList.find(x => x.kind === n.kind && x.ref === n.ref);
        if (f) f.unread = (f.unread || 0) + 1;
        this.toast({ title: n.label, kind: n.kind, changes: n.changes, notif: n });
        this.loadFollows();
      },
      toast(t) {
        const id = Date.now() + Math.random();
        this.toasts = [...this.toasts, { id, ...t }].slice(-4);
        setTimeout(() => this.dismissToast(id), t.error ? 6000 : 12000);
      },
      dismissToast(id) { this.toasts = this.toasts.filter(t => t.id !== id); },

      togglePanel(tab) {
        if (this.panelOpen && (!tab || tab === this.panelTab)) { this.panelOpen = false; return; }
        if (tab) this.panelTab = tab;
        this.panelOpen = true;
        this.loadNotifs();
        this.loadFollows();
        this.$nextTick(() => { const el = document.getElementById('follow-panel'); if (el) el.focus(); });
      },
      async markRead(ids) {
        const set = ids ? new Set(ids) : null;
        const changed = this.notifs.filter(n => !n.read && (!set || set.has(n.id)));
        if (!changed.length) return;
        for (const n of changed) n.read = true;
        this.unread = Math.max(0, this.unread - changed.length);
        for (const f of this.followList) {
          f.unread = Math.max(0, (f.unread || 0) - changed.filter(n => n.kind === f.kind && n.ref === f.ref).length);
        }
        try {
          await this.getJSON('/api/notifications/read', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(ids ? { ids } : {}),
          });
        } catch (e) { this.loadNotifs(); }
      },
      notifTime(at) {
        const d = new Date(at);
        if (isNaN(d)) return '';
        const diff = (Date.now() - d) / 1000;
        if (diff < 60) return 'à l’instant';
        if (diff < 3600) return 'il y a ' + Math.floor(diff / 60) + ' min';
        if (diff < 86400) return 'il y a ' + Math.floor(diff / 3600) + ' h';
        return d.toLocaleDateString('fr-FR', { day: 'numeric', month: 'short', year: d.getFullYear() === new Date().getFullYear() ? undefined : 'numeric' });
      },
      // "1 204 → 1 216 (+12)" for counts, "A → B" otherwise.
      changeText(c) {
        const num = s => /^-?\d+$/.test(s || '') ? Number(s) : null;
        const b = num(c.before), a = num(c.after);
        const show = s => (s === '' || s == null) ? '—' : s;
        if (b !== null && a !== null) {
          const d = a - b, f = n => n.toLocaleString('fr-FR');
          return f(b) + ' → ' + f(a) + ' (' + (d > 0 ? '+' : '−') + f(Math.abs(d)) + ')';
        }
        return show(c.before) + ' → ' + show(c.after);
      },
      fieldText(s) { return /^-?\d{4,}$/.test(s || '') ? Number(s).toLocaleString('fr-FR') : s; },
      visibleFields(f) { return (f.fields || []).filter(x => x.key[0] !== '_' && x.value !== ''); },
      followField(f, k) { const x = (f.fields || []).find(y => y.key === k); return x ? x.value : ''; },

      // Navigate to the followed item.
      openFollow(kind, ref, notif) {
        if (notif && !notif.read) this.markRead([notif.id]);
        this.panelOpen = false;
        const f = this.followList.find(x => x.kind === kind && x.ref === ref);
        switch (kind) {
          case 'texte':
            this.goLegis('textes');
            this.openTexte(ref);
            break;
          case 'depute':
            this.goLegis('deputes', { depute: ref, deputeNom: f ? f.label : '' });
            break;
          case 'groupe':
            this.drillGroupe(ref);
            break;
          case 'amendement': {
            const texte = f && this.followField(f, '_texte');
            if (texte) this.goLegis('amendements', { texte, texteTitre: (f.label.split(' — ')[1] || texte) });
            else window.open('https://www.assemblee-nationale.fr/dyn/17/amendements/' + encodeURIComponent(ref), '_blank', 'noopener');
            break;
          }
          case 'dossier':
            this.openDossier(ref);
            break;
        }
      },
      amdtURL(uid) { return 'https://www.assemblee-nationale.fr/dyn/17/amendements/' + encodeURIComponent(uid); },
    };
  };
})();
