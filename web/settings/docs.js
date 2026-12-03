// The Documentation page of the Settings dialog: the user manual
// (web/docs/*.md, served from /assets/docs/).
//
// Routes (item): none = the list of pages, doc:<id> = one document.
// No store: every visit is GET-only. The markdown files are first-party
// assets, rendered with marked; a link to another document opens it in place,
// any other link opens a new tab.
// Loaded after settings/shell.js and settings/docs-model.js, before settings.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.docsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const go = (route) => OS.shell && OS.shell.go(route);

  const ICON = `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20"/><path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z"/></svg>`;

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  const cache = new Map(); // page id -> markdown text
  let version = null;
  let renderSeq = 0;

  async function omnisVersion() {
    if (version != null) return version;
    let v = "dev";
    try {
      const r = await apiFetch("/api/update/status");
      if (r.ok) {
        const st = await r.json();
        if (st && st.current) v = String(st.current);
      }
    } catch (_) { /* best effort: "dev" */ }
    version = v;
    return v;
  }

  async function loadText(page) {
    let text = cache.get(page.id);
    if (text == null) {
      const r = await apiFetch("/assets/docs/" + page.file);
      if (!r.ok) throw new Error("HTTP " + r.status);
      text = await r.text();
      cache.set(page.id, text);
    }
    if (text.includes("{{OMNIS_VERSION}}")) {
      const v = await omnisVersion();
      text = text.replace(/\{\{OMNIS_VERSION\}\}/g, () => v);
    }
    return text;
  }

  function slug(text) {
    return text.toLowerCase().trim().replace(/[^\p{L}\p{N}\s-]/gu, "").replace(/\s+/g, "-");
  }

  function scrollToAnchor(body, anchor) {
    if (!anchor) return false;
    const t = Array.from(body.querySelectorAll("[id]")).find((n) => n.id === anchor);
    if (!t) return false;
    t.scrollIntoView({ block: "start" });
    return true;
  }

  // Give headings ids, route links: another document in place, #anchors within
  // the page, anything else in a new tab.
  function wireArticle(body) {
    const used = new Set();
    body.querySelectorAll("h1, h2, h3, h4, h5, h6").forEach((h) => {
      if (h.id) return;
      let s = slug(h.textContent) || "section";
      let id = s;
      for (let i = 2; used.has(id); i++) id = s + "-" + i;
      used.add(id);
      h.id = id;
    });
    body.querySelectorAll("a[href]").forEach((a) => {
      const href = a.getAttribute("href");
      if (href.startsWith("#")) {
        a.addEventListener("click", (e) => {
          e.preventDefault();
          let id = href.slice(1);
          try { id = decodeURIComponent(id); } catch (_) { /* keep the raw value */ }
          scrollToAnchor(body, id);
        });
        return;
      }
      const target = M.linkTarget(href);
      if (target) {
        a.addEventListener("click", async (e) => {
          e.preventDefault();
          await go({ section: "documentation", item: "doc:" + target.page });
          if (target.anchor) {
            const b = document.querySelector(".sx-doc-body");
            if (b) scrollToAnchor(b, target.anchor);
          }
        });
      } else {
        a.target = "_blank";
        a.rel = "noopener noreferrer";
      }
    });
  }

  function renderList(host) {
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.docs.filter"),
      groups: {},
      extraGroups: M.groups({ t: T }).map((g) => ({ label: g.label, items: g.pages })),
      renderRow: (p) => OS.ui.rowEl({
        icon: ICON,
        name: T(p.labelKey),
        onOpen: () => go({ section: "documentation", item: "doc:" + p.id }),
      }),
    });
  }

  async function renderDoc(host, id, seq) {
    const page = M.pageById(id);
    const idx = M.PAGES.indexOf(page);
    const body = el("div", "docs-article-body sx-doc-body");
    body.appendChild(el("p", "settings-hint", T("set.overview.loading")));
    const wrap = el("div", "sx-doc");
    const art = el("article", "docs-article sx-doc-article");
    art.tabIndex = -1;
    art.appendChild(body);
    wrap.appendChild(art);

    const nav = el("div", "sx-doc-nav");
    const mk = (p, label, cls) => {
      const b = el("button", "sx-action " + cls, label + (p ? ": " + T(p.labelKey) : ""));
      b.type = "button";
      if (!p) b.disabled = true;
      else b.addEventListener("click", () => go({ section: "documentation", item: "doc:" + p.id }));
      return b;
    };
    nav.appendChild(mk(M.PAGES[idx - 1], T("set.docs.prev"), "sx-doc-prev"));
    nav.appendChild(mk(M.PAGES[idx + 1], T("set.docs.next"), "sx-doc-next"));
    wrap.appendChild(nav);

    OS.ui.detailPage(host, {
      crumbs: [
        { label: T("settings.nav.documentation"), onClick: () => go({ section: "documentation" }) },
        { label: T(page.labelKey) },
      ],
      title: T(page.labelKey),
      blocks: [{ el: wrap }],
    });

    try {
      const text = await loadText(page);
      if (seq !== renderSeq || !body.isConnected) return;
      if (typeof marked !== "undefined") {
        // breaks:false — the global `breaks: true` of app.js is for streamed
        // chat output; hand-wrapped documentation must reflow.
        body.innerHTML = marked.parse(text, { breaks: false, gfm: true });
        wireArticle(body);
      } else {
        body.textContent = text;
      }
    } catch (e) {
      if (seq !== renderSeq || !body.isConnected) return;
      body.innerHTML = "";
      body.appendChild(el("p", "settings-error", T("set.docs.loadFailed", { error: (e && e.message) || String(e) })));
    }
  }

  function render(host, route) {
    const seq = ++renderSeq;
    const item = route && route.item;
    if (item && item.startsWith("doc:")) return renderDoc(host, item.slice(4), seq);
    return renderList(host);
  }

  function title() {
    const r = OS.shell && OS.shell.route ? OS.shell.route() : null;
    if (r && r.item && r.item.startsWith("doc:")) return T(M.pageById(r.item.slice(4)).labelKey);
    return T("settings.nav.documentation");
  }

  const search = () => M.docsSearchEntries({ t: T });

  if (M && OS.shell && OS.ui) {
    OS.shell.registerSection("documentation", { render, search, title });
  }
})();
