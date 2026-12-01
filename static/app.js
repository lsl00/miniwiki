/* MiniWiki 前端脚本：主题、移动端目录、前端 Markdown 预览、文章目录与附件上传。 */
(() => {
  "use strict";

  const $ = (sel) => document.querySelector(sel);

  const cookie = (name) => {
    const m = document.cookie.match(new RegExp("(?:^|; )" + name + "=([^;]*)"));
    return m ? decodeURIComponent(m[1]) : "";
  };
  const csrf = () => cookie("mw_csrf");

  // ---------- 深色 / 浅色 ----------
  const root = document.documentElement;
  const media = window.matchMedia("(prefers-color-scheme: dark)");
  const effective = () => root.dataset.theme || (media.matches ? "dark" : "light");

  const syncThemeBtn = () => {
    const btn = $("#theme-toggle");
    if (!btn) return;
    const dark = effective() === "dark";
    btn.textContent = dark ? "☾" : "☀";
    btn.title = dark ? "切换到浅色" : "切换到深色";
  };

  const themeBtn = $("#theme-toggle");
  if (themeBtn) {
    themeBtn.addEventListener("click", () => {
      root.dataset.theme = effective() === "dark" ? "light" : "dark";
      try {
        localStorage.setItem("mw-theme", root.dataset.theme);
      } catch (e) {
        /* 隐私模式下忽略 */
      }
      syncThemeBtn();
    });
  }
  if (media.addEventListener) {
    media.addEventListener("change", () => {
      if (!root.dataset.theme) syncThemeBtn();
    });
  }
  syncThemeBtn();

  // ---------- 移动端目录 ----------
  const navToggle = $("#nav-toggle");
  if (navToggle) {
    const setOpen = (open) => {
      document.body.classList.toggle("nav-open", open);
      navToggle.setAttribute("aria-expanded", String(open));
    };
    navToggle.addEventListener("click", () => setOpen(!document.body.classList.contains("nav-open")));
    const scrim = $("#scrim");
    if (scrim) scrim.addEventListener("click", () => setOpen(false));
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") setOpen(false);
    });
  }

  // ---------- 删除确认 ----------
  document.querySelectorAll("form[data-confirm]").forEach((form) => {
    form.addEventListener("submit", (e) => {
      if (!window.confirm(form.dataset.confirm)) e.preventDefault();
    });
  });

  // ---------- 文章目录（浏览页） ----------
  initTOC();

  // ---------- 编辑器 ----------
  const form = $("#editor-form");
  if (!form) return;

  const ta = $("#content");
  const preview = $("#preview");
  const uploadInput = $("#file-input");
  const pageID = form.dataset.page || "";
  let dirty = false;
  let timer = 0;

  // ---------- 前端 Markdown 预览 ----------
  const esc = (s) =>
    String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

  const push = (map, key, value) => {
    const list = map.get(key);
    if (list) list.push(value);
    else map.set(key, [value]);
  };

  // 页面索引直接取自侧边栏，不额外请求服务端。
  let pageIndex = null;
  const getIndex = () => {
    if (pageIndex) return pageIndex;
    const byID = new Map();
    const bases = new Map();
    const titles = new Map();
    document.querySelectorAll("#sidebar a[data-page-id]").forEach((a) => {
      const id = a.dataset.pageId;
      if (!id) return;
      byID.set(id.toLowerCase(), id);
      push(bases, id.split("/").pop().toLowerCase(), id);
      const title = (a.dataset.pageTitle || "").trim().toLowerCase();
      if (title) push(titles, title, id);
    });
    pageIndex = { byID, bases, titles };
    return pageIndex;
  };

  const normPath = (p) => {
    p = String(p).replace(/\\/g, "/");
    const abs = p.startsWith("/");
    const out = [];
    for (const seg of p.split("/")) {
      if (!seg || seg === ".") continue;
      if (seg === "..") {
        if (out.length && out[out.length - 1] !== "..") out.pop();
        else out.push("..");
      } else {
        out.push(seg);
      }
    }
    return (abs ? "/" : "") + out.join("/");
  };
  const dirOf = (id) => {
    const i = id.lastIndexOf("/");
    return i < 0 ? "" : id.slice(0, i);
  };
  const joinPath = (dir, p) => normPath((dir ? dir + "/" : "") + p);

  const cleanID = (id) => {
    id = String(id).replace(/\\/g, "/").trim().replace(/\.md$/i, "");
    if (!id || id.startsWith("/")) return "";
    const out = [];
    for (const seg of id.split("/")) {
      if (!seg || seg === "." || seg === ".." || seg.startsWith(".") || seg.startsWith("_")) return "";
      if (/[/\\:*?"<>|#%\x00-\x1f\x7f]/.test(seg)) return "";
      out.push(seg);
    }
    return out.join("/");
  };

  const encodePath = (id) => id.split("/").map(encodeURIComponent).join("/");
  const pageHref = (id, frag) => "/view/" + encodePath(id) + (frag ? "#" + encodeURIComponent(frag) : "");
  const editHref = (id) => "/edit/" + encodePath(id);

  const lookupID = (id) => {
    const key = String(id || "").trim().replace(/\.md$/i, "").toLowerCase();
    return key ? getIndex().byID.get(key) || null : null;
  };

  // 与服务端 docRef 保持一致：只处理 .md 相对链接和 /view/、/edit/ 路由。
  const docRef = (from, dest) => {
    let raw = String(dest || "").trim();
    if (!raw || raw.startsWith("#")) return null;
    if (/^[a-z][a-z0-9+.-]*:/i.test(raw) || raw.startsWith("//")) return null;
    let frag = "";
    const hash = raw.indexOf("#");
    if (hash >= 0) {
      frag = raw.slice(hash + 1);
      raw = raw.slice(0, hash);
    }
    raw = raw.split("?")[0];
    let p = raw;
    try {
      p = decodeURIComponent(raw);
    } catch (e) {
      /* 保持原样 */
    }
    let id;
    if (p.startsWith("/view/") || p.startsWith("/edit/")) {
      id = p.slice(6);
    } else if (p.startsWith("/")) {
      return null;
    } else {
      if (!/\.md$/i.test(p)) return null;
      id = joinPath(dirOf(from), p);
    }
    id = cleanID(id);
    return id ? { id, frag } : null;
  };

  const rewriteDocHref = (href, from) => {
    const d = docRef(from, href);
    if (!d) return { href: safeHref(href) };
    const real = lookupID(d.id);
    if (real) return { href: pageHref(real, d.frag) };
    return { href: editHref(d.id), missing: true };
  };

  const safeHref = (href) => {
    const h = String(href || "").trim();
    return /^(?:javascript|vbscript|data):/i.test(h.replace(/[\u0000-\u0020]/g, "")) ? "#" : h;
  };

  const safeImg = (src) => {
    const s = String(src || "").trim();
    return /^data:image\//i.test(s) ? s : safeHref(s);
  };

  const splitWiki = (raw) => {
    let ref = String(raw || "").trim();
    let label = "";
    let frag = "";
    const bar = ref.indexOf("|");
    if (bar >= 0) {
      label = ref.slice(bar + 1).trim();
      ref = ref.slice(0, bar).trim();
    }
    const hash = ref.indexOf("#");
    if (hash >= 0) {
      frag = ref.slice(hash + 1).trim();
      ref = ref.slice(0, hash).trim();
    }
    if (!label) label = ref;
    return { ref, label, frag };
  };

  const resolveWiki = (from, rawRef) => {
    const ref = String(rawRef || "").replace(/\\/g, "/");
    if (!ref) return null;
    for (const cand of [normPath(ref), joinPath(dirOf(from), ref)]) {
      const id = lookupID(cand);
      if (id) return id;
    }
    const base = ref.split("/").pop().toLowerCase();
    const byBase = getIndex().bases.get(base);
    if (byBase && byBase.length === 1) return byBase[0];
    const byTitle = getIndex().titles.get(ref.trim().toLowerCase());
    if (byTitle && byTitle.length === 1) return byTitle[0];
    return null;
  };

  const guessID = (from, rawRef) => cleanID(joinPath(dirOf(from), rawRef)) || "new-page";

  const wikiExtension = {
    name: "wiki",
    level: "inline",
    start(src) {
      return src.indexOf("[[");
    },
    tokenizer(src) {
      const m = /^\[\[([^\[\]\r\n]+)\]\]/.exec(src);
      if (m) return { type: "wiki", raw: m[0], ref: m[1] };
      return undefined;
    },
    renderer(token) {
      const { ref, label, frag } = splitWiki(token.ref);
      if (!ref) return esc(token.raw);
      const id = resolveWiki(pageID, ref);
      if (id) return `<a href="${esc(pageHref(id, frag))}">${esc(label)}</a>`;
      return `<a class="missing" href="${esc(editHref(guessID(pageID, ref)))}">${esc(label)}</a>`;
    },
  };

  let markedReady = false;
  const setupPreview = () => {
    if (markedReady) return true;
    if (!window.marked) return false;
    markedReady = true;
    window.marked.use({
      gfm: true,
      breaks: false,
      mangle: false,
      headerIds: true,
      headerPrefix: "",
      renderer: {
        // goldmark 默认转义原始 HTML，这里保持一致。
        html(html) {
          return esc(html);
        },
        link(href, title, text) {
          const r = rewriteDocHref(href, pageID);
          const t = title ? ` title="${title}"` : "";
          const c = r.missing ? ' class="missing"' : "";
          return `<a href="${esc(r.href)}"${t}${c}>${text}</a>`;
        },
        image(href, title, text) {
          const t = title ? ` title="${title}"` : "";
          return `<img src="${esc(safeImg(href))}" alt="${text}"${t}>`;
        },
      },
      extensions: [wikiExtension],
    });
    return true;
  };

  const renderPreview = () => {
    if (!markedReady) {
      preview.textContent = ta.value;
      return;
    }
    try {
      preview.innerHTML = window.marked.parse(ta.value);
    } catch (e) {
      /* 渲染失败时保留上一版预览 */
    }
  };

  const schedule = () => {
    clearTimeout(timer);
    timer = setTimeout(renderPreview, 150);
  };

  const insert = (text) => {
    const start = ta.selectionStart ?? ta.value.length;
    const end = ta.selectionEnd ?? start;
    ta.setRangeText(text, start, end, "end");
    ta.focus();
    dirty = true;
    schedule();
  };

  const upload = async (file) => {
    const data = new FormData();
    data.append("file", file, file.name || "pasted.png");
    try {
      const res = await fetch("/upload", {
        method: "POST",
        body: data,
        headers: { "X-CSRF-Token": csrf() },
      });
      if (!res.ok) {
        window.alert(await res.text());
        return;
      }
      const info = await res.json();
      insert(info.markdown + "\n");
    } catch (e) {
      window.alert("上传失败：" + e);
    }
  };

  ta.addEventListener("input", () => {
    dirty = true;
    schedule();
  });

  ta.addEventListener("keydown", (e) => {
    if (e.key === "Tab") {
      e.preventDefault();
      ta.setRangeText("  ", ta.selectionStart, ta.selectionEnd, "end");
      dirty = true;
      schedule();
    }
  });

  form.addEventListener("submit", () => {
    dirty = false;
  });

  window.addEventListener("beforeunload", (e) => {
    if (!dirty) return;
    e.preventDefault();
    e.returnValue = "";
  });

  ta.addEventListener("paste", (e) => {
    const files = Array.from((e.clipboardData && e.clipboardData.files) || []);
    if (!files.length) return;
    e.preventDefault();
    files.forEach(upload);
  });

  ta.addEventListener("dragover", (e) => e.preventDefault());
  ta.addEventListener("drop", (e) => {
    const files = Array.from((e.dataTransfer && e.dataTransfer.files) || []);
    if (!files.length) return;
    e.preventDefault();
    files.forEach(upload);
  });

  if (uploadInput) {
    uploadInput.addEventListener("change", () => {
      Array.from(uploadInput.files || []).forEach(upload);
      uploadInput.value = "";
    });
  }

  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
      e.preventDefault();
      form.requestSubmit();
    }
  });

  setupPreview();
  renderPreview();
  if (!markedReady) {
    window.addEventListener("load", () => {
      if (setupPreview()) renderPreview();
    });
  }

  // ---------- 文章目录 ----------
  function initTOC() {
    const body = document.querySelector(".markdown-body");
    const rail = document.getElementById("toc-rail");
    const nav = document.getElementById("toc");
    if (!body || !rail || !nav) return;

    const heads = Array.from(body.querySelectorAll("h2, h3, h4")).filter((h) => h.textContent.trim());
    if (heads.length < 2) return;

    const items = heads.map((h, i) => {
      if (!h.id) h.id = "toc-" + i;
      const li = document.createElement("li");
      li.className = "lvl-" + h.tagName.slice(1);
      const a = document.createElement("a");
      a.href = "#" + h.id;
      a.textContent = h.textContent.trim();
      li.append(a);
      nav.append(li);
      return { h, a };
    });
    rail.hidden = false;

    let ticking = false;
    const update = () => {
      let active = items[0];
      for (const item of items) {
        if (item.h.getBoundingClientRect().top <= 80) active = item;
        else break;
      }
      if (window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 2) {
        active = items[items.length - 1];
      }
      for (const item of items) {
        const on = item === active;
        item.a.classList.toggle("active", on);
        if (on) item.a.setAttribute("aria-current", "true");
        else item.a.removeAttribute("aria-current");
      }
    };
    const onScroll = () => {
      if (ticking) return;
      ticking = true;
      requestAnimationFrame(() => {
        update();
        ticking = false;
      });
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    update();
  }
})();
