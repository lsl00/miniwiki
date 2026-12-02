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
  initLinkPreviews();
  clearSavedDraft();

  // ---------- 编辑器 ----------
  const form = $("#editor-form");
  if (!form) return;

  const ta = $("#content");
  const preview = $("#preview");
  const uploadInput = $("#file-input");
  const toolbar = $("#md-toolbar");
  const tableTools = $("#table-tools");
  const pageID = form.dataset.page;
  const original = ta.value;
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
    const pages = new Map();
    document.querySelectorAll("#sidebar a[data-page-id]").forEach((a) => {
      const id = a.dataset.pageId;
      if (!id) return;
      const key = id.toLowerCase();
      if (!byID.has(key) || id < byID.get(key)) byID.set(key, id);
      push(bases, id.split("/").pop().toLowerCase(), id);
      const title = a.dataset.pageTitle.trim();
      pages.set(id, title);
      if (title) push(titles, title.toLowerCase(), id);
    });
    pageIndex = { byID, bases, titles, pages };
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
    id = id.trim().replace(/\.md$/i, "");
    const { pages, byID } = getIndex();
    return pages.has(id) ? id : byID.get(id.toLowerCase());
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
    if (!d) return { href };
    const real = lookupID(d.id);
    if (real) return { href: pageHref(real, d.frag) };
    return { href: editHref(d.id), missing: true };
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
        link(href, title, text) {
          const r = rewriteDocHref(href, pageID);
          const t = title ? ` title="${title}"` : "";
          const c = r.missing ? ' class="missing"' : "";
          return `<a href="${esc(r.href)}"${t}${c}>${text}</a>`;
        },
        image(href, title, text) {
          const t = title ? ` title="${title}"` : "";
          return `<img src="${esc(href)}" alt="${text}"${t}>`;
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

  // ---------- 编辑命令 ----------
  const replaceRange = (text, start, end) => {
    ta.focus();
    ta.setSelectionRange(start, end);
    let done = false;
    try {
      done = document.execCommand("insertText", false, text);
    } catch (e) {
      done = false;
    }
    if (!done) {
      ta.setRangeText(text, start, end, "end");
      ta.dispatchEvent(new Event("input", { bubbles: true }));
    }
  };

  const selectedLineRange = () => {
    const s = ta.selectionStart;
    const e = ta.selectionEnd;
    const start = ta.value.lastIndexOf("\n", s - 1) + 1;
    let end = ta.value.indexOf("\n", e);
    if (end < 0) end = ta.value.length;
    if (e > s && ta.value[e - 1] === "\n") end = e - 1;
    return { start, end, s, e, hadSel: s !== e };
  };

  const toggleLines = (re, prefix, numbered) => {
    const r = selectedLineRange();
    const lines = ta.value.slice(r.start, r.end).split("\n");
    const all = lines.every((line) => re.test(line));
    const out = lines
      .map((line, i) => {
        if (all) return line.replace(re, "$1");
        if (re.test(line)) return line;
        return line.replace(/^(\s*)/, (m, indent) => indent + (numbered ? i + 1 + ". " : prefix));
      })
      .join("\n");
    replaceRange(out, r.start, r.end);
    if (r.hadSel) ta.setSelectionRange(r.start, r.start + out.length);
    else ta.setSelectionRange(r.start + out.length, r.start + out.length);
  };

  const toggleHeading = () => {
    const r = selectedLineRange();
    const lines = ta.value.slice(r.start, r.end).split("\n");
    const all = lines.every((line) => /^\s*##\s+/.test(line));
    const out = lines
      .map((line) => {
        if (all) return line.replace(/^(\s*)##\s+/, "$1");
        const h = line.match(/^(\s*)#{1,6}\s+/);
        if (h) return h[1] + "## " + line.slice(h[0].length);
        return line.replace(/^(\s*)/, "$1## ");
      })
      .join("\n");
    replaceRange(out, r.start, r.end);
    if (r.hadSel) ta.setSelectionRange(r.start, r.start + out.length);
    else ta.setSelectionRange(r.start + out.length, r.start + out.length);
  };

  const wrapSelection = (before, after, placeholder) => {
    const s = ta.selectionStart;
    const e = ta.selectionEnd;
    const sel = ta.value.slice(s, e);
    const body = sel || placeholder || "";
    replaceRange(before + body + after, s, e);
    const start = s + before.length;
    ta.setSelectionRange(start, start + body.length);
  };

  const insertLink = () => {
    const s = ta.selectionStart;
    const e = ta.selectionEnd;
    const sel = ta.value.slice(s, e);
    if (sel) {
      replaceRange("[" + sel + "](url)", s, e);
      const start = s + sel.length + 3;
      ta.setSelectionRange(start, start + 3);
    } else {
      replaceRange("[链接文字](url)", s, e);
      ta.setSelectionRange(s + 1, s + 5);
    }
  };

  const blankBefore = (pos) => {
    const pre = ta.value.slice(0, pos);
    return pre === "" ? "" : pre.endsWith("\n\n") ? "" : pre.endsWith("\n") ? "\n" : "\n\n";
  };

  const insertCodeBlock = () => {
    const s = ta.selectionStart;
    const e = ta.selectionEnd;
    const sel = ta.value.slice(s, e);
    const before = s === 0 || ta.value[s - 1] === "\n" ? "" : "\n";
    const after = e >= ta.value.length || ta.value[e] === "\n" ? "" : "\n";
    replaceRange(before + "```\n" + sel + "\n```" + after, s, e);
    const start = s + before.length + 4;
    ta.setSelectionRange(start, start + sel.length);
  };

  const insertTable = () => {
    const s = ta.selectionStart;
    const e = ta.selectionEnd;
    const before = blankBefore(s);
    const after = ta.value[e] === "\n" || e >= ta.value.length ? "" : "\n";
    const skeleton = "| 列 1 | 列 2 |\n| --- | --- |\n|  |  |";
    replaceRange(before + skeleton + after, s, e);
    const at = ta.value.indexOf("列 1", s + before.length);
    ta.setSelectionRange(at, at + 3);
  };

  const insertHr = () => {
    const s = ta.selectionStart;
    const before = blankBefore(s);
    replaceRange(before + "---\n", s, ta.selectionEnd);
    const pos = s + before.length + 4;
    ta.setSelectionRange(pos, pos);
  };

  const indentLines = (outdent) => {
    const s = ta.selectionStart;
    const e = ta.selectionEnd;
    const start = ta.value.lastIndexOf("\n", s - 1) + 1;
    let end = ta.value.indexOf("\n", e);
    if (end < 0) end = ta.value.length;
    if (e > s && ta.value[e - 1] === "\n") end = e - 1;
    const out = ta.value
      .slice(start, end)
      .split("\n")
      .map((line) => (outdent ? line.replace(/^ {1,2}/, "") : "  " + line))
      .join("\n");
    replaceRange(out, start, end);
    if (s === e) {
      const pos = Math.max(start, Math.min(start + out.length, s + out.length - (end - start)));
      ta.setSelectionRange(pos, pos);
    } else {
      ta.setSelectionRange(start, start + out.length);
    }
  };

  // ---------- 表格工具 ----------
  const textLines = () => {
    const out = [];
    const v = ta.value;
    let p = 0;
    while (true) {
      const e = v.indexOf("\n", p);
      if (e < 0) {
        out.push({ start: p, end: v.length, text: v.slice(p) });
        break;
      }
      out.push({ start: p, end: e, text: v.slice(p, e) });
      p = e + 1;
    }
    return out;
  };

  const isTableLine = (s) => s.includes("|") && s.trim() !== "";
  const isSeparator = (s) => {
    const t = s.trim();
    return t.includes("|") && t.includes("-") && /^\|?[\s:|-]+\|?$/.test(t);
  };

  const cellSpans = (text) => {
    const pipes = [];
    let esc = false;
    let code = false;
    for (let i = 0; i < text.length; i++) {
      const ch = text[i];
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === "\\") {
        esc = true;
        continue;
      }
      if (ch === "`") {
        code = !code;
        continue;
      }
      if (ch === "|" && !code) pipes.push(i);
    }
    const lead = /^\s*\|/.test(text);
    const trail = /\|\s*$/.test(text);
    const start = lead && pipes.length ? pipes[0] + 1 : 0;
    const raw = [];
    let prev = start;
    for (const p of pipes) {
      if (p < start) continue;
      if (p > prev) raw.push([prev, p]);
      prev = p + 1;
    }
    if (!trail) raw.push([prev, text.length]);
    const spans = raw.map(([s, e]) => {
      while (s < e && /\s/.test(text[s])) s++;
      while (e > s && /\s/.test(text[e - 1])) e--;
      return [s, e];
    });
    return { lead, trail, pipes, raw, spans };
  };

  const splitCells = (text) => {
    const { lead, trail, raw } = cellSpans(text);
    return { cells: raw.map(([s, e]) => text.slice(s, e).trim()), lead, trail };
  };

  const lineAt = (pos) => {
    const v = ta.value;
    const start = v.lastIndexOf("\n", pos - 1) + 1;
    let end = v.indexOf("\n", pos);
    if (end < 0) end = v.length;
    return { start, end, text: v.slice(start, end) };
  };

  const tableAt = (pos) => {
    // 普通段落里键入时不做全量分行。
    if (!lineAt(pos).text.includes("|")) return null;
    const lines = textLines();
    let li = 0;
    while (li < lines.length - 1 && pos > lines[li].end) li++;
    const line = lines[li];
    if (!line.text.includes("|")) return null;
    let top = li;
    let bot = li;
    while (top > 0 && isTableLine(lines[top - 1].text)) top--;
    while (bot + 1 < lines.length && isTableLine(lines[bot + 1].text)) bot++;
    const block = lines.slice(top, bot + 1);
    const sepRel = block.findIndex((l) => isSeparator(l.text));
    if (sepRel < 1) return null;
    const ncols = splitCells(block[sepRel - 1].text).cells.length;
    if (ncols < 1) return null;
    const info = { lines, top, bot, sep: top + sepRel, row: li - top, ncols };
    const { spans } = cellSpans(line.text);
    const rel = pos - line.start;
    let col = 0;
    for (let i = 0; i < spans.length; i++) {
      if (spans[i][0] <= rel) col = i;
    }
    info.col = Math.max(0, Math.min(col, ncols - 1));
    info.spans = spans;
    return info;
  };

  const rebuildRow = (text, cells, lead, trail) => {
    const indent = (text.match(/^\s*/) || [""])[0];
    let out = cells.map((c) => c.trim()).join(" | ");
    if (lead) out = "| " + out;
    if (trail) out += " |";
    return indent + out;
  };

  const replaceTable = (info, newLines, lineIdx, col) => {
    const start = info.lines[info.top].start;
    const end = info.lines[info.bot].end;
    replaceRange(newLines.join("\n"), start, end);
    let off = start;
    for (let i = 0; i < lineIdx; i++) off += newLines[i].length + 1;
    const line = newLines[Math.min(lineIdx, newLines.length - 1)] || "";
    const { spans } = cellSpans(line);
    const span = spans[Math.min(col, spans.length - 1)] || [0, 0];
    ta.setSelectionRange(off + span[0], off + span[1]);
    refreshTableTools();
  };

  const addTableRow = (info, after) => {
    const sepRel = info.sep - info.top;
    let at;
    if (info.row <= sepRel) at = sepRel + 1;
    else at = after ? info.row + 1 : info.row;
    const { lead, trail } = cellSpans(info.lines[info.sep].text);
    const indent = (info.lines[info.top].text.match(/^\s*/) || [""])[0];
    let row = Array(info.ncols).fill("").join(" | ");
    if (lead) row = "| " + row;
    if (trail) row += " |";
    const newLines = info.lines.slice(info.top, info.bot + 1).map((l) => l.text);
    newLines.splice(at, 0, indent + row);
    replaceTable(info, newLines, at, 0);
  };

  const deleteTableRow = (info) => {
    const sepRel = info.sep - info.top;
    if (info.row <= sepRel) return;
    const newLines = info.lines.slice(info.top, info.bot + 1).map((l) => l.text);
    newLines.splice(info.row, 1);
    replaceTable(info, newLines, Math.min(info.row, newLines.length - 1), 0);
  };

  const addTableCol = (info, side) => {
    const at = side === "left" ? info.col : info.col + 1;
    const newLines = [];
    for (let i = info.top; i <= info.bot; i++) {
      const text = info.lines[i].text;
      const { cells, lead, trail } = splitCells(text);
      while (cells.length < info.ncols) cells.push("");
      cells.splice(at, 0, i === info.sep ? "---" : "");
      newLines.push(rebuildRow(text, cells, lead, trail));
    }
    replaceTable(info, newLines, info.row, at);
  };

  const deleteTableCol = (info) => {
    if (info.ncols <= 1) return;
    const newLines = [];
    for (let i = info.top; i <= info.bot; i++) {
      const text = info.lines[i].text;
      const { cells, lead, trail } = splitCells(text);
      while (cells.length < info.ncols) cells.push("");
      cells.splice(info.col, 1);
      newLines.push(rebuildRow(text, cells, lead, trail));
    }
    replaceTable(info, newLines, info.row, Math.min(info.col, info.ncols - 2));
  };

  const cycleAlign = (info) => {
    const text = info.lines[info.sep].text;
    const { cells, lead, trail } = splitCells(text);
    while (cells.length < info.ncols) cells.push("---");
    const cur = cells[info.col].trim();
    let next;
    if (cur.startsWith(":") && cur.endsWith(":")) next = "---:";
    else if (cur.endsWith(":")) next = "---";
    else if (cur.startsWith(":")) next = ":---:";
    else next = ":---";
    cells[info.col] = next;
    const newLines = info.lines.slice(info.top, info.bot + 1).map((l) => l.text);
    newLines[info.sep - info.top] = rebuildRow(text, cells, lead, trail);
    replaceTable(info, newLines, info.row, info.col);
  };

  const selectCell = (info, lineIdx, col) => {
    const line = info.lines[lineIdx];
    if (!line) return;
    const { spans } = cellSpans(line.text);
    if (!spans.length) return;
    const span = spans[Math.max(0, Math.min(col, spans.length - 1))];
    ta.setSelectionRange(line.start + span[0], line.start + span[1]);
  };

  const tableTab = (info, back) => {
    const sepRel = info.sep - info.top;
    const lastRow = info.bot - info.top;
    const row = info.row;
    const col = info.col;
    if (!back) {
      if (col < info.spans.length - 1) {
        selectCell(info, info.top + row, col + 1);
      } else {
        let next = row + 1;
        if (next === sepRel) next++;
        if (next <= lastRow && next !== sepRel) selectCell(info, info.top + next, 0);
        else addTableRow(info, true);
      }
    } else if (col > 0) {
      selectCell(info, info.top + row, col - 1);
    } else if (row > sepRel) {
      let prev = row - 1;
      if (prev === sepRel) prev--;
      if (prev >= 0) selectCell(info, info.top + prev, Number.MAX_SAFE_INTEGER);
    }
    refreshTableTools();
  };

  const continueList = () => {
    const s = ta.selectionStart;
    if (s !== ta.selectionEnd) return false;
    const start = ta.value.lastIndexOf("\n", s - 1) + 1;
    const end = ta.value.indexOf("\n", s);
    const line = ta.value.slice(start, end < 0 ? ta.value.length : end);
    const m = line.match(/^(\s*)([-*+] \[[ xX]\] |[-*+] |\d+\. |> )/);
    if (!m) return false;
    if (line.slice(s - start).trim() !== "") return false;
    if (line.slice(m[0].length).trim() === "") {
      const lineEnd = end < 0 ? ta.value.length : end;
      replaceRange("\n", start, lineEnd);
      const pos = start + 1;
      ta.setSelectionRange(pos, pos);
      return true;
    }
    let marker = m[2];
    if (/^\d+\./.test(marker)) marker = parseInt(marker, 10) + 1 + ". ";
    else if (/^[-*+] \[/.test(marker)) marker = "- [ ] ";
    const insert = "\n" + m[1] + marker;
    replaceRange(insert, s, s);
    const pos = s + insert.length;
    ta.setSelectionRange(pos, pos);
    return true;
  };

  const refreshTableTools = () => {
    if (!tableTools) return;
    const info = tableAt(ta.selectionStart);
    tableTools.hidden = !info;
    if (!info) return;
    const sepRel = info.sep - info.top;
    const set = (name, disabled) => {
      const btn = tableTools.querySelector('[data-table="' + name + '"]');
      if (btn) btn.disabled = disabled;
    };
    set("row-delete", info.row <= sepRel);
    set("row-before", info.row <= sepRel);
    set("col-delete", info.ncols <= 1);
  };

  const format = (action) => {
    switch (action) {
      case "h2":
        toggleHeading();
        break;
      case "bold":
        wrapSelection("**", "**", "");
        break;
      case "italic":
        wrapSelection("*", "*", "");
        break;
      case "strike":
        wrapSelection("~~", "~~", "");
        break;
      case "code": {
        const sel = ta.value.slice(ta.selectionStart, ta.selectionEnd);
        const fence = sel.includes("`") ? "``" : "`";
        wrapSelection(fence, fence, "");
        break;
      }
      case "codeblock":
        insertCodeBlock();
        break;
      case "link":
        insertLink();
        break;
      case "image":
        if (uploadInput) uploadInput.click();
        return;
      case "ul":
        toggleLines(/^(\s*)[-*+]\s+/, "- ", false);
        break;
      case "ol":
        toggleLines(/^(\s*)\d+\.\s+/, "1. ", true);
        break;
      case "task":
        toggleLines(/^(\s*)[-*+]\s+\[[ xX]\]\s+/, "- [ ] ", false);
        break;
      case "quote":
        toggleLines(/^(\s*)>\s?/, "> ", false);
        break;
      case "table":
        insertTable();
        break;
      case "hr":
        insertHr();
        break;
    }
    refreshTableTools();
  };

  const insert = (text) => {
    const start = ta.selectionStart ?? ta.value.length;
    const end = ta.selectionEnd ?? start;
    replaceRange(text, start, end);
    ta.setSelectionRange(start + text.length, start + text.length);
    refreshTableTools();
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

  const draft = initDraft();
  const completion = initCompletion();
  ta.addEventListener("input", () => {
    dirty = ta.value !== original;
    schedule();
    refreshTableTools();
    draft.schedule();
  });

  ta.addEventListener("keydown", (e) => {
    if (e.isComposing || completion.handleKey(e)) return;
    const mod = e.metaKey || e.ctrlKey;
    if (mod && !e.shiftKey && !e.altKey) {
      const k = e.key.toLowerCase();
      if (k === "b" || k === "i" || k === "k") {
        e.preventDefault();
        format(k === "b" ? "bold" : k === "i" ? "italic" : "link");
        return;
      }
    }
    if (e.key === "Tab") {
      const info = tableAt(ta.selectionStart);
      if (info) {
        e.preventDefault();
        tableTab(info, e.shiftKey);
        return;
      }
      if (e.shiftKey || ta.selectionStart !== ta.selectionEnd) {
        e.preventDefault();
        indentLines(e.shiftKey);
        return;
      }
      e.preventDefault();
      const s = ta.selectionStart;
      const en = ta.selectionEnd;
      replaceRange("  ", s, en);
      ta.setSelectionRange(s + 2, s + 2);
      return;
    }
    if (e.key === "Enter" && !e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey) {
      const info = tableAt(ta.selectionStart);
      if (info) {
        e.preventDefault();
        addTableRow(info, true);
        return;
      }
      if (continueList()) e.preventDefault();
    }
  });

  form.addEventListener("submit", () => {
    draft.submit();
    dirty = false;
  });

  window.addEventListener("pageshow", (e) => {
    if (e.persisted) dirty = ta.value !== original;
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

  // 工具栏按钮用 mousedown 阻止抢焦点，保持 textarea 选区。
  const keepFocus = (e) => {
    if (e.target.closest && e.target.closest("button")) e.preventDefault();
  };
  if (toolbar) {
    toolbar.addEventListener("mousedown", keepFocus);
    toolbar.addEventListener("click", (e) => {
      const btn = e.target.closest("button[data-md]");
      if (btn) format(btn.dataset.md);
    });
  }
  if (tableTools) {
    tableTools.addEventListener("mousedown", keepFocus);
    tableTools.addEventListener("click", (e) => {
      const btn = e.target.closest("button[data-table]");
      if (!btn || btn.disabled) return;
      const info = tableAt(ta.selectionStart);
      if (!info) return;
      switch (btn.dataset.table) {
        case "row-after":
          addTableRow(info, true);
          break;
        case "row-before":
          addTableRow(info, false);
          break;
        case "col-right":
          addTableCol(info, "right");
          break;
        case "col-left":
          addTableCol(info, "left");
          break;
        case "row-delete":
          deleteTableRow(info);
          break;
        case "col-delete":
          deleteTableCol(info);
          break;
        case "align":
          cycleAlign(info);
          break;
      }
      refreshTableTools();
    });
  }
  ta.addEventListener("keyup", refreshTableTools);
  ta.addEventListener("mouseup", refreshTableTools);
  ta.addEventListener("select", refreshTableTools);

  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
      e.preventDefault();
      form.requestSubmit();
    }
  });

  setupPreview();
  renderPreview();
  refreshTableTools();
  if (!markedReady) {
    window.addEventListener("load", () => {
      if (setupPreview()) renderPreview();
    });
  }

  // ---------- WikiLink 补全 ----------
  function initCompletion() {
    const list = $("#wiki-options");
    let request;
    let timer;
    let active = 0;
    let composing = false;

    const close = () => {
      clearTimeout(timer);
      request?.abort();
      list.hidden = true;
      ta.removeAttribute("aria-activedescendant");
    };

    const select = (index) => {
      active = index;
      Array.from(list.children).forEach((item, i) => item.setAttribute("aria-selected", String(i === index)));
      const item = list.children[index];
      ta.setAttribute("aria-activedescendant", item.id);
      item.scrollIntoView({ block: "nearest" });
    };

    const update = () => {
      close();
      const cursor = ta.selectionStart;
      if (composing || cursor !== ta.selectionEnd) return;
      const before = ta.value.slice(ta.value.lastIndexOf("\n", cursor - 1) + 1, cursor);
      const match = /\[\[([^\[\]|\n]*)$/.exec(before);
      if (!match || (match.index > 0 && before[match.index - 1] === "\\")) return;
      const [, ref, fragment] = /^([^#]*)(?:#(.*))?$/.exec(match[1]);
      const after = /^(?:([^\[\]\n]*)\]\]|\])/.exec(ta.value.slice(cursor));
      const suffix = after?.[1] || "";
      const label = suffix.includes("|") ? suffix.slice(suffix.indexOf("|")) : "";
      const start = cursor - match[1].length;
      const end = cursor + (after?.[0].length || 0);

      const show = (items) => {
        if (!items.length) return;
        list.replaceChildren(...items.map(({ title, detail, target }, i) => {
          const item = document.createElement("li");
          item.id = `wiki-option-${i}`;
          item.setAttribute("role", "option");
          const main = document.createElement("span");
          main.textContent = title;
          const path = document.createElement("small");
          path.textContent = detail;
          item.append(main, path);
          item.addEventListener("mousedown", (e) => e.preventDefault());
          item.addEventListener("click", () => {
            replaceRange(target + label + "]]", start, end);
            if (fragment === undefined) {
              const next = start + target.length;
              ta.setSelectionRange(next, next);
            }
            close();
          });
          return item;
        }));
        list.hidden = false;
        select(0);
      };

      if (fragment === undefined) {
        const query = ref.trim().toLowerCase();
        const items = [];
        for (const [id, title] of getIndex().pages) {
          if (/[\[\]]/.test(id)) continue;
          const keys = [id.toLowerCase(), title.toLowerCase()];
          const score = keys.includes(query) ? 0 : keys.some((key) => key.startsWith(query)) ? 1 :
            keys.some((key) => key.includes(query)) ? 2 : 3;
          if (score < 3) items.push({ title, detail: id, target: id, score });
        }
        items.sort((a, b) => a.score - b.score || a.detail.localeCompare(b.detail));
        show(items.slice(0, 8));
      } else if (ref.trim()) {
        const query = fragment.trim().toLowerCase();
        const params = new URLSearchParams({ from: pageID, ref: ref.trim() });
        const controller = new AbortController();
        request = controller;
        timer = setTimeout(async () => {
          try {
            const res = await fetch("/api/page-info?" + params, { signal: controller.signal });
            if (!res.ok) return;
            const { headings = [] } = await res.json();
            if (!controller.signal.aborted && ta.selectionStart === cursor && ta.selectionEnd === cursor) {
              show(headings.filter(({ id, title }) => !/[\[\]|]/.test(id) &&
                (id.toLowerCase().includes(query) || title.toLowerCase().includes(query)))
                .slice(0, 8).map(({ id, title }) => ({ title, detail: "#" + id, target: ref + "#" + id })));
            }
          } catch {
            // 建议不可用时仍可直接输入链接。
          }
        }, 120);
      }
    };

    ta.addEventListener("input", update);
    ta.addEventListener("compositionstart", () => { composing = true; close(); });
    ta.addEventListener("compositionend", () => { composing = false; update(); });
    ta.addEventListener("blur", close);
    ta.addEventListener("pointerdown", close);
    return {
      handleKey(e) {
        if (e.key === "Escape") close();
        if (list.hidden || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return false;
        if (e.key === "ArrowDown" || e.key === "ArrowUp") {
          const count = list.children.length;
          select((active + (e.key === "ArrowDown" ? 1 : count - 1)) % count);
        } else if (e.key === "Enter" || e.key === "Tab") {
          list.children[active].click();
        } else {
          if (["ArrowLeft", "ArrowRight", "Home", "End", "PageUp", "PageDown"].includes(e.key)) close();
          return false;
        }
        e.preventDefault();
        return true;
      },
    };
  }

  // ---------- 本地草稿 ----------
  function readDraft(key) {
    try {
      return JSON.parse(localStorage.getItem(key));
    } catch {
      return null;
    }
  }

  function clearSavedDraft() {
    const url = new URL(location.href);
    const token = url.searchParams.get("savedDraft");
    if (!token) return;
    try {
      const pending = JSON.parse(sessionStorage.getItem("mw-submitted-draft"));
      if (pending?.token !== token) return;
      if (readDraft(pending.key)?.token === token) localStorage.removeItem(pending.key);
      sessionStorage.removeItem("mw-submitted-draft");
      url.searchParams.delete("savedDraft");
      history.replaceState(history.state, "", url);
    } catch {
      // 浏览器可能禁用本地存储。
    }
  }

  function initDraft() {
    const key = "mw-draft:" + pageID;
    const version = form.dataset.version;
    const notice = $("#draft-notice");
    const status = $("#draft-status");
    const saved = readDraft(key);
    let written;
    let timer;

    const remove = (record) => {
      try {
        if (record && readDraft(key)?.token === record.token) localStorage.removeItem(key);
      } catch {
        // 本地存储不可用。
      }
    };

    const persist = () => {
      clearTimeout(timer);
      timer = undefined;
      if (ta.value === original) {
        remove(written);
        written = undefined;
        return;
      }
      if (written?.text === ta.value && readDraft(key)?.token === written.token) return;
      const bytes = crypto.getRandomValues(new Uint8Array(16));
      const token = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
      const record = { token, version, text: ta.value };
      try {
        localStorage.setItem(key, JSON.stringify(record));
        written = record;
        status.hidden = true;
      } catch {
        status.hidden = false;
      }
    };

    if (typeof saved?.text === "string" && saved.text !== original) {
      const changed = saved.version !== version;
      $("#draft-message").textContent = changed ? "正文已有改动，恢复前可对照本地草稿。" : "找到未保存的本地草稿。";
      $("#draft-original").value = original;
      $("#draft-copy").value = saved.text;
      $("#draft-compare").open = changed;
      notice.hidden = false;
      $("#draft-restore").addEventListener("click", () => {
        notice.hidden = true;
        replaceRange(saved.text, 0, ta.value.length);
        persist();
      });
      $("#draft-discard").addEventListener("click", () => {
        remove(saved);
        notice.hidden = true;
      });
    } else {
      remove(saved);
    }

    window.addEventListener("pagehide", () => { if (timer) persist(); });
    document.addEventListener("visibilitychange", () => {
      if (document.hidden && timer) persist();
    });
    return {
      schedule() {
        clearTimeout(timer);
        timer = setTimeout(persist, 250);
      },
      submit() {
        persist();
        form.elements.draft.value = "";
        if (written?.text !== ta.value) return;
        try {
          sessionStorage.setItem("mw-submitted-draft", JSON.stringify({ key, token: written.token }));
          form.elements.draft.value = written.token;
        } catch {
          // 保留草稿供下次打开编辑器时恢复。
        }
      },
    };
  }

  // ---------- 阅读页链接预览 ----------
  function initLinkPreviews() {
    const article = $(".view-page .markdown-body");
    if (!article) return;
    const tooltip = document.createElement("div");
    tooltip.id = "wiki-link-preview";
    tooltip.className = "wiki-link-preview";
    tooltip.setAttribute("role", "tooltip");
    tooltip.hidden = true;
    document.body.append(tooltip);
    let target;
    let timer;
    let request;

    const close = () => {
      clearTimeout(timer);
      request?.abort();
      if (target?.getAttribute("aria-describedby") === tooltip.id) target.removeAttribute("aria-describedby");
      target = undefined;
      tooltip.hidden = true;
    };

    const show = (e) => {
      const link = e.target.closest("a[href]");
      if (!link || link === target) return;
      close();
      const url = new URL(link.href, location.href);
      if (url.origin !== location.origin || !url.pathname.startsWith("/view/")) return;
      let params;
      try {
        params = new URLSearchParams({ p: decodeURIComponent(url.pathname.slice(6)), section: decodeURIComponent(url.hash.slice(1)) });
      } catch {
        return;
      }
      target = link;
      const controller = new AbortController();
      request = controller;
      timer = setTimeout(async () => {
        try {
          const res = await fetch("/api/page-info?" + params, { signal: controller.signal });
          if (!res.ok) return;
          const { title, excerpt } = await res.json();
          if (controller.signal.aborted) return;
          const heading = document.createElement("strong");
          heading.textContent = title;
          tooltip.replaceChildren(heading);
          if (excerpt) {
            const text = document.createElement("p");
            text.textContent = excerpt;
            tooltip.append(text);
          }
          tooltip.hidden = false;
          const rect = link.getBoundingClientRect();
          const { offsetWidth: width, offsetHeight: height } = tooltip;
          tooltip.style.left = Math.max(8, Math.min(rect.left, document.documentElement.clientWidth - width - 8)) + "px";
          tooltip.style.top = Math.max(8, rect.bottom + height + 12 < window.innerHeight ? rect.bottom + 6 : rect.top - height - 6) + "px";
          if (!link.hasAttribute("aria-describedby")) link.setAttribute("aria-describedby", tooltip.id);
        } catch {
          // 预览失败时链接仍可直接打开。
        }
      }, 300);
    };

    article.addEventListener("pointerover", (e) => { if (e.pointerType !== "touch") show(e); });
    article.addEventListener("pointerout", (e) => { if (target?.contains(e.target) && !target.contains(e.relatedTarget)) close(); });
    article.addEventListener("focusin", show);
    article.addEventListener("focusout", close);
    document.addEventListener("keydown", (e) => { if (e.key === "Escape") close(); });
    window.addEventListener("scroll", close, { passive: true });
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
