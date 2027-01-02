"use strict";
const $ = (sel) => document.querySelector(sel);
const main = $("main"),
  editor = $("#editor"),
  drawer = $("#drawer");
const paths = {
  assets: "M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z",
  graph: "M9 3h6v5H9zM3 16h6v5H3zM15 16h6v5h-6zM12 8v4M6 16v-4h12v4",
  history: "M3 11a9 9 0 1 1 2 7M3 5v6h6M12 7v5l3 2",
  host: "M4 4h16v6H4zM4 14h16v6H4zM7 7h1M7 17h1",
  cluster: "M12 2 5 6l7 4 7-4-7-4ZM5 6v7l7 4 7-4V6M12 10v7M3 16l9 5 9-5",
  app: "M4 4h6v6H4zM14 14h6v6h-6zM4 14h6v6H4zM17 3v8m-4-4h8",
  owner: "M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0M4 20a8 6 0 0 1 16 0",
  add: "M12 5v14M5 12h14",
  close: "m6 6 12 12M6 18 18 6",
  search: "M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0ZM16 16l5 5",
  sync: "M3 10a9 9 0 0 1 16-4l2 3m0-6v6h-6M21 14A9 9 0 0 1 5 18l-2-3m0 6v-6h6",
  edit: "m4 16 12-12 4 4L8 20l-5 1 1-5ZM13 7l4 4",
  left: "m15 5-7 7 7 7",
  right: "m9 5 7 7-7 7",
  down: "m6 9 6 6 6-6",
  arrow: "M4 12h16m-6-6 6 6-6 6",
  link: "M10 13a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2m3 6a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2",
  logout: "M10 4H4v16h6m-1-8h12m-6-6 6 6-6 6",
  help: "M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0M9 9a3 3 0 1 1 4 3q-1 .5-1 2m0 3v.1",
  check: "m5 12 4 4 10-10",
  filter: "M3 6h18M6 12h12M9 18h6",
  model: "M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z",
};
const icon = (key, n = 18) =>
  `<svg aria-hidden="true" width="${n}" height="${n}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="${Object.hasOwn(paths, key) ? paths[key] : paths.assets}"/></svg>`;
const titles = {
  assets: "资产台账",
  graph: "关系拓扑",
  history: "变更记录",
  model: "模型与订阅",
};
let labels = {},
  definitions = [],
  kinds = [],
  graphKind = "",
  graphType = "";
const fieldTypes = {
  string: "文本",
  number: "数字",
  enum: "枚举",
  tags: "标签",
  date: "日期",
  ref: "资产引用",
};
const modelClass = (code) =>
  ["host", "app", "cluster", "owner"].includes(code) ? code : "custom-type";
const kindLabel = (code) => kinds.find((k) => k.code === code)?.name || code;
const defsFor = (type) => definitions.filter((d) => d.type_code === type);
const fields = {
  name: "名称",
  status: "状态",
  created: "创建资产",
  belongs_to: "归属",
  contains: "下属资产",
  hostname: "主机名",
  ip: "IP 地址",
  os: "操作系统",
  arch: "系统架构",
  kernel: "内核版本",
  cpu: "CPU 核数",
  memory: "内存",
  agent_version: "Agent 版本",
  manage_host_id: "Manage 主机 ID",
  last_heartbeat_at: "最近心跳",
  manage_cluster_id: "来源集群 ID",
  manage_project_id: "Manage 部门 ID",
  manage_project_name: "所属部门",
  manage_cluster_name: "所属环境",
  manage_resource_id: "主机 UUID",
  manage_source: "来源实例",
  manage_k8s_uid: "Kubernetes UID / 标识",
  manage_k8s_namespace: "命名空间",
  manage_k8s_name: "资源名称",
  description: "描述",
  team: "团队",
  contact: "联系方式",
  note: "备注",
};
const esc = (v) =>
  String(v ?? "").replace(
    /[&<>"']/g,
    (k) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        k
      ],
  );
const text = (v) =>
  typeof v === "object" ? JSON.stringify(v) : String(v ?? "");
const date = (v) =>
  !v ? "—" : new Date(v).toLocaleString("sv-SE", { hour12: false });
const status = (v) => (v === "active" ? "在用" : "已退役");
const badge = (t) =>
  `<span class="badge ${modelClass(t)}">${icon(t, 17)}</span>`;
const pill = (v) => `<span class="pill ${v}">${status(v)}</span>`;
const btn = (action, content, id = "", cls = "") =>
  (["edit", "create", "unlink", "addlink"].includes(action) && !canWrite()) ||
  (["sync", "revertbatch"].includes(action) && !globalView())
    ? ""
    : `<button type="button" class="${cls}" data-do="${action}" data-id="${id}">${content}</button>`;
const closeBtn = `<button class="icon" type="button" data-do="close" aria-label="关闭">${icon("close")}</button>`;
const select = (opts, selected) =>
  Object.entries(opts)
    .map(
      ([k, v]) =>
        `<option value="${esc(k)}" ${selected === k ? "selected" : ""}>${esc(v)}</option>`,
    )
    .join("");
const empty = (msg) => `<div class="empty">${icon("assets", 32)}${msg}</div>`;
let me,
  section,
  selected,
  types = [],
  sync,
  unassigned = 0,
  noticeTimer,
  searchTimer,
  targetTimer,
  viewSeq = 0,
  detailSeq = 0;
const emptyFilter = () => ({
  type: "",
  status: "",
  freshness: "",
  node_identity: "",
  q: "",
  pool: false,
  key: "",
  value: "",
});
const nodeIdentities = {
  node_uid: "节点 UID",
  host_reference: "主机标识",
  unknown: "标识待核实",
};
function nodeLabel(c) {
  if (c.type !== "k8s_node" || !c.discovered) return "";
  return Object.hasOwn(nodeIdentities, c.node_identity)
    ? nodeIdentities[c.node_identity]
    : nodeIdentities.unknown;
}
function nodeSource(c) {
  if (!nodeLabel(c)) return "";
  const description =
    c.node_identity === "host_reference"
      ? "主机标识（上游未提供节点 UID）"
      : c.node_identity === "node_uid"
        ? "节点 UID（由上游上报）"
        : "标识待核实（缺失或不一致）";
  return `<dt>标识来源</dt><dd>${description}</dd>`;
}
const freshness = {
  fresh: "近期采集",
  stale: "采集超期",
  manual: "手工录入",
};
function collectionLabel(c) {
  if (!c.discovered) return freshness.manual;
  if (c.freshness === "stale")
    return `<span class="overdue">${freshness.stale}</span>`;
  return c.freshness === "fresh" ? freshness.fresh : "自动同步";
}
let filter = emptyFilter(),
  page = 1,
  perPage = 10,
  graphID = 0;
function toast(msg) {
  const el = $("#toast");
  el.hidden = false;
  if (el.showPopover && !el.matches(":popover-open")) el.showPopover();
  el.textContent = msg;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(
    () => (el.hidePopover?.(), (el.hidden = true)),
    3200,
  );
}
function safe(fn) {
  return async (...args) => {
    try {
      await fn(...args);
    } catch (e) {
      if (e.message) toast(e.message);
    }
  };
}
let project = "",
  accessEpoch = 0,
  checking = false,
  leaving = false;
const roles = {
  member: "部门成员 · 只读",
  admin: "部门管理员",
  global: "超级管理员",
};
const activeProject = () => me?.access?.projects.find((p) => p.id === project);
const globalView = () => !me?.access || (me.access.global && !project);
const canWrite = () =>
  globalView() || ["admin", "global"].includes(activeProject()?.role);

function resetView() {
  ++accessEpoch;
  ++viewSeq;
  ++detailSeq;
  clearTimeout(searchTimer);
  clearTimeout(targetTimer);
  drawer.close();
  editor.close();
  drawer.replaceChildren();
  editor.replaceChildren();
  main.replaceChildren();
  $("#scope").replaceChildren();
  $("nav").replaceChildren();
  $("#account").replaceChildren();
  $("#toast").textContent = "";
  types = [];
  labels = {};
  definitions = [];
  kinds = [];
  graphKind = "";
  graphType = "";
  selected = null;
  graphID = 0;
  page = 1;
  filter = emptyFilter();
}

function chooseProject(id) {
  project = id || "";
  if (project) sessionStorage.setItem("ark.project", project);
  else sessionStorage.removeItem("ark.project");
}

function showAccessProblem(offline = false) {
  resetView();
  const state = me?.access?.state;
  const [title, message] = offline
    ? ["暂时无法核对部门权限", "请稍后重试。恢复连接前，资产和变更记录已隐藏。"]
    : state === "disabled"
      ? ["Manage 账号已停用", "请联系 Manage 管理员核对账号状态。"]
      : state === "unlinked"
        ? [
            "先登录 Manage 控制台",
            "用同一个 Zeus 账号登录 Manage，再由管理员将你加入部门。完成后回到这里刷新权限。",
          ]
        : [
            "尚未加入可访问的部门",
            "请联系 Manage 管理员分配部门和角色。加入后即可查看该部门的资产。",
          ];
  $("#account").innerHTML = logoutButton();
  main.innerHTML = `<section class="login panel"><img width="55" src="/mark.svg" alt=""><h1>${title}</h1><p>${message}</p><div class="access-actions">${manageLink(me?.manage_console_origin)}${btn("reauthorize", icon("sync", 16) + "刷新权限", "", "primary")}</div></section>`;
}

function logoutButton() {
  return `<button class="icon logout" data-do="logout" aria-label="统一退出" title="退出 Manage、Ark 和 Zeus">${icon("logout")}<span>统一退出</span></button>`;
}
function renderScope() {
  const directory = me?.access;
  if (!directory) return;
  if (project && !activeProject()) chooseProject("");
  if (!directory.global && !project)
    chooseProject(directory.selected || directory.projects[0]?.id);
  const current = activeProject();
  const options = directory.projects
    .map(
      (p) =>
        `<option value="${esc(p.id)}" ${p.id === project ? "selected" : ""}>${esc(p.name)}</option>`,
    )
    .join("");
  $("#scope").innerHTML = `<label for="project">Manage 部门</label>
    <select id="project" aria-label="切换部门">${directory.global ? '<option value="">全部部门</option>' : ""}${options}</select>
    <span class="role ${canWrite() ? "admin" : ""}">${roles[current?.role || "global"]}</span>
    <span class="scope-note">${globalView() ? "含未分配资产，可管理全库同步" : canWrite() ? "可维护本部门的资产与关系" : "可查看本部门的资产、拓扑和变更"}</span>`;
}

// Re-read grants on focus and while the tab is visible. A server decision is
// still required on every business request, independently of this UI check.
async function checkAccess(force = false) {
  if (checking || leaving || me?.demo || (!force && (!me || document.hidden)))
    return;
  checking = true;
  try {
    const current = await api("auth/me");
    if (force || JSON.stringify(current) !== JSON.stringify(me)) {
      resetView();
      me = current;
      await navigate();
    }
  } finally {
    checking = false;
  }
}

async function api(path, method = "GET", data) {
  const epoch = accessEpoch;
  const headers = { "Content-Type": "application/json", "X-Ark-Request": "1" };
  if (project && !path.startsWith("auth/")) headers["X-Ark-Project"] = project;
  const res = await fetch("/api/v1/" + path, {
    method,
    headers,
    body: data === undefined ? undefined : JSON.stringify(data),
  });
  const json = res.status === 401 ? null : await res.json().catch(() => ({}));
  if (epoch !== accessEpoch && path !== "auth/logout") throw Error("");
  if (
    res.status === 401 ||
    (res.status === 403 && json.code === "access_denied")
  ) {
    resetView();
    chooseProject("");
    me = null;
    loginPage(res.status === 403);
    throw Error("");
  }
  if (res.status === 503 && json.code === "access_unavailable") {
    showAccessProblem(true);
    me = null;
    throw Error("");
  }
  if (res.status === 403) {
    showAccessProblem();
    me = null;
    throw Error("部门权限已改变或操作超出范围，请刷新权限");
  }
  if (json.code === "logout_incomplete") {
    resetView();
    me = null;
    loginPage();
    throw Error("已退出 Ark，未能确认统一退出");
  }
  if (!res.ok) throw Error(json.message || "请求失败");
  return json.data;
}
function loginPage(denied = false) {
  $("nav").innerHTML = "";
  $("#account").innerHTML = "";
  if (denied || location.hash === "#/sso/callback?error=access_denied") {
    main.innerHTML = `<section class="login panel"><img width="55" src="/mark.svg" alt=""><h1>暂无 Ark 维护权限</h1><p>请联系管理员开通访问权限。部门内的业务归属可在 TuxBuddy 控制台查看。</p><a class="primary button" href="#/sso/redirect">重新验证权限 ${icon("arrow")}</a></section>`;
    return;
  }
  const failed =
    location.hash.includes("error=") ||
    location.hash.startsWith("#/sso/callback");
  main.innerHTML = `<section class="login panel"><img width="55" src="/mark.svg" alt=""><h1>${failed ? "登录未完成" : "登录 Ark CMDB"}</h1><p>${failed ? "授权已过期或被取消，请重新登录。" : "使用企业账号访问资产台账和关系拓扑。"}</p><a class="primary button" href="#/sso/redirect">统一身份登录 ${icon("arrow")}</a></section>`;
}
function manageLink(origin) {
  if (!origin || !/^https:\/\/[^\s/@?#\\]+$/i.test(origin)) return "";
  try {
    const url = new URL(origin);
    if (url.origin === location.origin || url.port === "0") return "";
    return `<a class="manage-link" href="${esc(url.origin)}/#/manage/sso/redirect" target="_blank" rel="noopener noreferrer" aria-label="打开 TuxBuddy 控制台（新窗口）">${icon("app", 16)}<span>控制台</span></a>`;
  } catch {
    return "";
  }
}
async function navigate() {
  drawer.close();
  editor.close();
  clearTimeout(searchTimer);
  const hash = location.hash.slice(2);
  if (hash.split("?")[0] === "sso/redirect") {
    const hint = new URLSearchParams(hash.split("?")[1]).get("project_id");
    chooseProject(/^[1-9][0-9]{0,19}$/.test(hint || "") ? hint : "");
    main.innerHTML = empty("正在前往统一身份登录…");
    location.replace("/api/v1/auth/oidc/login");
    return;
  }
  if (!me) {
    me = await api("auth/me");
    if (me.access) project = sessionStorage.getItem("ark.project") || "";
    else chooseProject("");
  }
  if (hash.startsWith("sso/callback")) {
    location.replace("#/assets");
    return;
  }
  if (
    me.access &&
    (me.access.state !== "active" ||
      (!me.access.global && !me.access.projects.length))
  ) {
    showAccessProblem();
    return;
  }
  renderScope();
  const [route, id] = hash.split("/");
  section = Object.hasOwn(titles, route) ? route : "assets";
  if (section === "graph") graphID = Number(id) || 0;
  page = 1;
  document.title = titles[section] + " · Ark CMDB";
  $("nav").innerHTML = Object.entries(titles)
    .map(
      ([k, title]) =>
        `<a href="#/${k}" class="${section === k ? "current" : ""}">${icon(k)}${title}</a>`,
    )
    .join("");
  $("#account").innerHTML =
    `${me.demo ? '<span class="demo">演示环境</span>' : manageLink(me.manage_console_origin)}<button data-do="help" class="icon" aria-label="使用帮助">${icon("help", 20)}</button><span class="avatar">${esc(me.user.slice(0, 1))}</span><span class="username">${esc(me.user)}</span>${me.demo ? "" : logoutButton()}`;
  await refresh();
}
async function refresh() {
  const seq = ++viewSeq;
  const [models, state, pool, defs, relations] = await Promise.all([
    api("ci-types"),
    globalView() ? api("sync") : Promise.resolve({ scoped: true }),
    api("cis?unassigned=true&page_size=1"),
    api("ci-attribute-defs"),
    api("relation-kinds"),
  ]);
  if (seq !== viewSeq) return;
  types = models.map((t) => {
    if (!t.auto_sync) return t;
    if (t.code === "k8s_node") return { ...t, name: "K8s 节点记录" };
    if (t.code === "k8s_pod") return { ...t, name: "K8s Pod" };
    return t;
  });
  labels = Object.fromEntries(types.map((t) => [t.code, t.name]));
  definitions = defs || [];
  kinds = relations || [];
  sync = state;
  unassigned = pool.total;
  if (section === "model") return modelPage(seq);
  if (section === "graph") return graph(seq);
  if (section === "history") return historyPage(seq);
  const showIdentity =
    filter.type === "k8s_node" &&
    types.some((t) => t.code === filter.type && t.auto_sync);
  if (!showIdentity) filter.node_identity = "";
  const searchable = defsFor(filter.pool ? "host" : filter.type).filter(
    (d) => d.searchable,
  );
  if (!searchable.some((d) => d.key === filter.key)) {
    filter.key = "";
    filter.value = "";
  }
  const total = types.reduce((n, t) => n + t.count, 0);
  main.innerHTML = `<div class="page-head"><h1>资产台账</h1><div class="actions">
 ${btn("sync", icon("sync", 16) + (sync.running ? "同步中…" : "同步主机"), "", "secondary")}
 ${btn("create", icon("add") + "新建资产", "", "primary")}</div></div>
 <section class="cards">${types.map((t) => `<button data-do="type" data-id="${t.code}" aria-pressed="${filter.type === t.code}" class="panel card ${modelClass(t.code)}"><span>${esc(t.name)}</span><strong>${t.count}</strong><svg class="art" aria-hidden="true"><use href="/art.svg#${modelClass(t.code) === "custom-type" ? "app" : t.code}"/></svg></button>`).join("")}</section>
 <section class="panel inventory"><div class="toolbar">
 <div class="tabs">${btn("all", `全部资产 <small>${total}</small>`, "", !filter.pool && !filter.type ? "current" : "")}
 ${filter.type ? btn("all", esc(labels[filter.type]) + icon("close", 14), "", "current") : ""}
 ${btn("pool", `未归属主机 <small>${unassigned}</small>`, "", filter.pool ? "current" : "")}</div>
 <div class="tools"><label class="search">${icon("search", 17)}<input id="search" type="search" aria-label="搜索资产" placeholder="搜索资产名称或 IP" value="${esc(filter.q)}"></label>
 <label class="select">${icon("sync", 16)}<select id="freshness" aria-label="筛选采集时效">${select({ "": "全部时效", ...freshness }, filter.freshness)}</select>${icon("down", 14)}</label>
 <label class="select">${icon("filter", 17)}<select id="status" aria-label="筛选状态" ${filter.pool ? "disabled" : ""}>${select({ "": "全部状态", active: "在用", retired: "已退役" }, filter.status)}</select>${icon("down", 14)}</label></div></div>
 ${showIdentity ? `<div class="field-filter"><label for="node_identity">标识来源</label><select id="node_identity">${select({ "": "全部节点记录", ...nodeIdentities }, filter.node_identity)}</select><span class="muted">主机标识用于关联 Pod，无法据此确认主机已加入集群。</span></div>` : ""}
 ${
   searchable.length
     ? `<div class="field-filter"><label for="attr-key">字段筛选</label><select id="attr-key">${select({ "": "选择字段", ...Object.fromEntries(searchable.map((d) => [d.key, d.label])) }, filter.key)}</select>
 <input id="attr-value" aria-label="字段值" type="search" ${filter.key ? "" : "disabled"} value="${esc(filter.value)}" placeholder="输入完整值匹配">${btn("clearattr", "清除", "", "link")}</div>`
     : ""
 }
 <div id="results"></div></section>
 <div class="source-info">${icon("sync", 14)}${sync.scoped ? "主机与环境来自 Manage，部门权限实时核对" : !sync.enabled ? (me.demo ? "演示数据仅保存在内存中" : "尚未配置 Manage 数据源") : esc(sync.error) || (sync.finished_at ? "最近同步于 " + date(sync.finished_at) : "正在等待首次同步")}</div>`;
  await list();
}
function pager(p) {
  const last = Math.max(1, Math.ceil(p.total / p.page_size));
  const step = (n, content, dis, cls = "") =>
    `<button data-do="page" class="step ${cls}" data-id="${n}" ${dis ? "disabled" : ""}>${content}</button>`;
  const numbers = [...new Set([1, page - 1, page, page + 1, last])]
    .filter((n) => n >= 1 && n <= last)
    .sort((a, b) => a - b);
  return `<footer><span>共 ${p.total} 条</span><div class="tools"><select id="size" aria-label="每页条数">${select({ 10: "10 条 / 页", 20: "20 条 / 页", 50: "50 条 / 页" }, String(perPage))}</select>
 ${step(page - 1, icon("left", 15), page === 1)}
 ${numbers.map((n, i) => (i && n > numbers[i - 1] + 1 ? "…" : "") + step(n, n, false, page === n ? "active" : "")).join("")}
 ${step(page + 1, icon("right", 15), page === last)}</div></footer>`;
}
function info(c) {
  const a = c.attributes;
  const source = nodeLabel(c);
  if (source) return source;
  if (c.type === "k8s_pod" && c.discovered)
    return esc(a.manage_k8s_namespace || "—");
  if (c.type === "host")
    return `<span class="ip">${esc(a.ip || "—")}</span> <span class="os">${esc(a.os)}</span>`;
  return esc(
    c.type === "owner"
      ? [a.team, a.contact].filter(Boolean).join(" · ")
      : a.description || "—",
  );
}
function nameBtn(c) {
  return btn("detail", badge(c.type) + `<b>${esc(c.name)}</b>`, c.id, "entity");
}
async function list() {
  const seq = ++viewSeq;
  const query = new URLSearchParams({
    type: filter.type,
    status: filter.status,
    freshness: filter.freshness,
    node_identity: filter.node_identity,
    q: filter.q,
    unassigned: filter.pool,
    page,
    page_size: perPage,
  });
  if (filter.key && filter.value.trim()) {
    query.set("attr_key", filter.key);
    const field = definitions.find(
      (d) =>
        d.type_code === (filter.pool ? "host" : filter.type) &&
        d.key === filter.key,
    );
    let value = filter.value.trim();
    if (field?.value_type === "tags")
      value = JSON.stringify(splitValues(value));
    if (field?.value_type === "number" && Number.isFinite(Number(value)))
      value = String(Number(value));
    query.set("attr_value", value);
  }
  const p = await api("cis?" + query);
  if (seq !== viewSeq) return;
  const rows = p.list
    .map(
      (
        c,
      ) => `<tr><td>${nameBtn(c)}</td><td>${esc(labels[c.type])}</td><td class="facts">${info(c)}</td>
 <td>${c.parents?.map((r) => btn("detail", esc(r.name), r.id, "parent")).join(" ") || '<span class="muted">—</span>'}</td>
 <td>${pill(c.status)}<span class="mobile-source">${collectionLabel(c)}</span></td><td class="source">${icon(c.discovered ? "sync" : "edit", 14)} ${collectionLabel(c)}</td><td class="date">${date(c.discovered ? c.last_seen : c.updated_at)}</td>
 <td><div class="rowactions">${btn("detail", "详情", c.id, "link")}${btn("edit", "编辑", c.id, "link")}</div></td></tr>`,
    )
    .join("");
  const hint =
    filter.freshness === "stale"
      ? '<p class="age-hint">仅显示超过两个同步周期未采集或缺少采集时间的资产。请核对数据源，采集超期不代表资产已下线。</p>'
      : "";
  $("#results").innerHTML =
    hint +
    (rows
      ? `<div class="scroll"><table><thead><tr>${["资产名称", "类型", "IP / 资产信息", "归属", "状态", "采集时效", "最近采集 / 更新", "操作"].map((n) => `<th>${n}</th>`).join("")}</tr></thead><tbody>${rows}</tbody></table></div>${pager(p)}`
      : empty(
          filter.q ||
            filter.type ||
            filter.pool ||
            filter.status ||
            filter.freshness
            ? "暂无符合筛选条件的资产"
            : "还没有资产。同步主机或新建集群、应用和负责人。",
        ));
}
function display(k, v) {
  if (k === "memory" && Number(v) > 0)
    return (
      (Number(v) / 1048576).toLocaleString("zh-CN", {
        maximumFractionDigits: 2,
      }) + " GiB"
    );
  if (k === "last_heartbeat_at") return v > 0 ? date(v * 1000) : "—";
  if (k === "status") return status(v);
  return Array.isArray(v) ? v.join(" · ") : text(v) || "—";
}
function changeValue(c, key) {
  const v = c[key];
  if (!v) return "—";
  if (c.field.startsWith("attributes.")) {
    try {
      return esc(display(c.field.slice(11), JSON.parse(v)));
    } catch {}
  }
  return esc(display(c.field, v));
}
function changeTitle(c) {
  const key = c.field.replace(/^attributes\./, "");
  return esc(Object.hasOwn(fields, key) ? fields[key] : key);
}
function changeSource(c) {
  return esc(c.actor) + " · " + (c.source === "sync" ? "同步" : "手工");
}
async function historyPage(seq) {
  const p = await api(`changes?page=${page}&page_size=${perPage}`);
  if (viewSeq !== seq) return;
  main.innerHTML = `<div class="page-head"><h1>变更记录</h1>${btn("reload", icon("sync", 16) + "刷新", "", "secondary")}</div>
 <section class="panel">${!p.total ? empty("暂无记录") : `<div class="scroll"><table class="history"><thead><tr><th>变更时间</th><th>资产名称</th><th>字段</th><th>变更前</th><th>变更后</th><th>操作人 / 来源</th></tr></thead><tbody>${p.list.map((c) => `<tr><td class="date">${date(c.created_at)}</td><td>${btn("detail", esc(c.ci_name), c.ci_id, "link")}</td><td>${changeTitle(c)}</td><td>${changeValue(c, "old_value")}</td><td>${changeValue(c, "new_value")}</td><td>${changeSource(c)}</td></tr>`).join("")}</tbody></table></div>${pager(p)}`}</section>`;
}
function relationRows(c, incoming) {
  const rows = c.relations.filter((r) =>
    incoming ? r.dst_ci_id === c.id : r.src_ci_id === c.id,
  );
  return `<h3>${incoming ? "指向本资产" : "本资产指向"} · ${rows.length}</h3>${rows.map((r) => `<div class="related">${nameBtn(incoming ? r.src : r.dst)}<small>${esc(kindLabel(r.kind))}</small>${r.managed ? '<span class="muted">Manage 同步</span>' : btn("unlink", "解除", r.id, "subtle")}</div>`).join("") || '<p class="muted">暂无关联</p>'}`;
}
async function detail(id, tab = "info") {
  const seq = ++detailSeq;
  const c = await api("cis/" + id);
  if (detailSeq !== seq) return;
  selected = c;
  const tabs = {
    info: "基本信息",
    relations: "关联关系 " + c.relations.length,
    changes: "变更记录",
  };
  let body = "";
  if (tab === "info") {
    const attrs = { ...c.attributes };
    const fieldLabels = nodeLabel(c)
      ? {
          ...fields,
          manage_k8s_uid:
            c.node_identity === "node_uid" ? "节点 UID" : "来源标识",
        }
      : fields;
    body = `<h3>资产属性</h3><dl>${
      Object.entries(attrs)
        .map(
          ([k, v]) =>
            `<dt>${esc(Object.hasOwn(fieldLabels, k) ? fieldLabels[k] : defsFor(c.type).find((d) => d.key === k)?.label || k)}</dt><dd>${esc(display(k, v))}</dd>`,
        )
        .join("") || "<dt>暂无属性</dt>"
    }</dl>
 <h3>来源信息</h3><dl><dt>资产编号</dt><dd>CI-${c.id}</dd><dt>数据来源</dt><dd>${c.discovered ? "Manage 自动同步" : "手工录入"}</dd>
 ${nodeSource(c)}<dt>创建时间</dt><dd>${date(c.created_at)}</dd><dt>更新时间</dt><dd>${date(c.updated_at)}</dd>${c.discovered ? `<dt>最近采集</dt><dd>${date(c.last_seen)}</dd><dt>采集时效</dt><dd>${collectionLabel(c)}${c.freshness === "stale" ? (c.last_seen ? "（超过两个同步周期）" : "（暂无采集时间）") : ""}</dd>` : ""}</dl>`;
  } else if (tab === "relations") {
    body = `${btn("addlink", icon("add") + "添加关系", c.id, "secondary")}${relationRows(c, false)}${relationRows(c, true)}`;
  } else {
    body =
      c.changes
        .map(
          (log) =>
            `<div class="event"><strong>${changeTitle(log)}</strong><div>${changeValue(log, "old_value")} ${icon("arrow", 14)} ${changeValue(log, "new_value")}</div><small>${date(log.created_at)} · ${changeSource(log)}</small></div>`,
        )
        .join("") || empty("暂无变更记录");
  }
  drawer.innerHTML = `<div class="dialog-head"><h2>资产详情</h2>${closeBtn}</div>
 <div class="subject">${badge(c.type)}<div><h2>${esc(c.name)}</h2><span>${esc(labels[c.type])}</span> ${pill(c.status)}</div></div>
 <div class="tabs">${Object.entries(tabs)
   .map(([k, v]) => btn("tab", v, k, k === tab ? "current" : ""))
   .join("")}</div><section class="inside">${body}</section>
 <div class="dialog-foot">${btn("graph", icon("graph", 16) + "查看拓扑", id, "secondary")}${btn("edit", icon("edit", 16) + "编辑资产", id, "primary")}</div>`;
  if (!drawer.open) drawer.showModal();
  drawer.scrollTop = 0;
}

function modal(title, body, submit, save = "保存") {
  editor.innerHTML = `<form><div class="dialog-head"><h2>${title}</h2>${closeBtn}</div><div class="formbody">${body}<div class="error" role="alert"></div></div><div class="dialog-foot"><button type="button" class="secondary" data-do="close">取消</button><button class="primary">${save}</button></div></form>`;
  const form = $("#editor form");
  form.onsubmit = async (e) => {
    e.preventDefault();
    const confirm = $("#editor .primary");
    confirm.disabled = true;
    try {
      await submit(new FormData(form));
    } catch (e) {
      $("#editor .error").textContent = e.message;
    } finally {
      confirm.disabled = false;
    }
  };
  if (!editor.open) editor.showModal();
}
const splitValues = (v) =>
  v
    .split(/[,，]/)
    .map((x) => x.trim())
    .filter(Boolean);
function dynamicControl(d, v) {
  const opts = `name="${esc(d.key)}" ${d.required ? "required" : ""}`;
  let control;
  if (d.value_type === "enum") {
    control = `<select ${opts}><option value="">请选择</option>${(d.enum_values || []).map((x) => `<option value="${esc(x)}" ${v === x ? "selected" : ""}>${esc(x)}</option>`).join("")}</select>`;
  } else {
    const kind = { number: "number", date: "date" }[d.value_type] || "text";
    const extra =
      {
        number: 'step="any"',
        tags: 'placeholder="多个标签用逗号分隔"',
        ref: 'inputmode="numeric" pattern="[1-9][0-9]*" placeholder="填写可见资产的数字编号"',
      }[d.value_type] || "";
    control = `<input type="${kind}" ${opts} ${extra} maxlength="512" value="${esc(Array.isArray(v) ? v.join(", ") : v)}">`;
  }
  return `<label>${esc(d.label)}${d.required ? " *" : ""}${control}</label>`;
}
function customFields(type, attrs, discovered = false) {
  const keys = discovered
    ? ["note"]
    : type === "owner"
      ? ["team", "contact", "manage_project_id"]
      : type === "host"
        ? ["note"]
        : type === "app"
          ? ["description", "manage_project_id"]
          : ["description"];
  if (me?.access && !discovered && !keys.includes("manage_project_id"))
    keys.push("manage_project_id");
  const base = keys
    .map((k) => {
      if (k === "manage_project_id" && me?.access) {
        if (project)
          return `<label>所属部门<input disabled value="${esc(activeProject()?.name)}"></label>`;
        const options = me.access.projects
          .map(
            (p) =>
              `<option value="${esc(p.id)}" ${attrs[k] === p.id ? "selected" : ""}>${esc(p.name)}</option>`,
          )
          .join("");
        return `<label>所属部门<select name="manage_project_id"><option value="">未分配（仅超级管理员可见）</option>${options}</select></label>`;
      }
      return `<label>${k === "manage_project_id" ? "共享到 Manage 部门 ID（留空仅 Ark 可见）" : fields[k]}${k === "note" || k === "description" ? `<textarea name="${k}" rows="4" maxlength="2000">${esc(attrs[k])}</textarea>` : `<input name="${k}" maxlength="200" value="${esc(attrs[k])}">`}</label>`;
    })
    .join("");
  const groups = new Map();
  for (const d of defsFor(type)) {
    const group = d.field_group || "扩展属性";
    groups.set(
      group,
      (groups.get(group) || "") + dynamicControl(d, attrs[d.key]),
    );
  }
  return (
    base +
    [...groups]
      .map(
        ([group, html]) =>
          `<fieldset><legend>${esc(group)}</legend>${html}</fieldset>`,
      )
      .join("")
  );
}
async function edit(id) {
  const c = id ? await api("cis/" + id) : null;
  const type =
    c?.type ||
    (filter.type && types.some((t) => t.code === filter.type && !t.auto_sync)
      ? filter.type
      : "cluster");
  const attrs = c?.attributes || {};
  modal(
    c ? "编辑资产" : "新建资产",
    `<label>资产类型<select name="type" ${c ? "disabled" : ""}>${select(
      c
        ? labels
        : Object.fromEntries(
            types
              .filter(function (t) {
                return !t.auto_sync;
              })
              .map(function (t) {
                return [t.code, t.name];
              }),
          ),
      type,
    )}</select></label>
 <label>资产名称<input name="name" required maxlength="191" placeholder="请输入资产名称" value="${esc(c?.name)}" ${c?.discovered ? "disabled" : ""}></label>
 <label>状态<select name="status">${select({ active: "在用", retired: "已退役" }, c?.status)}</select></label>
 <div id="custom">${customFields(type, attrs, c?.discovered)}</div>`,
    async (form) => {
      const { name, type, status, ...values } = Object.fromEntries(form);
      for (const d of defsFor(c?.type || type)) {
        const value = values[d.key];
        if (!value?.trim()) values[d.key] = null;
        else if (d.value_type === "number") values[d.key] = Number(value);
        else if (d.value_type === "tags") values[d.key] = splitValues(value);
      }
      const data = {
        status,
        attributes: c?.discovered ? values : { ...attrs, ...values },
      };
      if (!c?.discovered) data.name = name;
      if (!c) data.type = type;
      const saved = await api(
        c ? "cis/" + id : "cis",
        c ? "PUT" : "POST",
        data,
      );
      editor.close();
      await refresh();
      if (drawer.open || !c) await detail(saved.id);
      toast(c ? "资产已更新" : "资产已创建");
    },
    c ? "保存修改" : "创建资产",
  );
  $("#editor select[name=type]").onchange = (e) => {
    $("#custom").innerHTML = customFields(e.target.value, {});
  };
}
function pickTarget(onPick, except = 0) {
  const scope = editor.open ? editor : main;
  const s = scope.querySelector(".target-search"),
    result = scope.querySelector(".targets"),
    type = scope.querySelector(".target-type");
  let seq = 0,
    num = 1;
  const load = async () => {
    const ticket = ++seq;
    const p = await api(
      "cis?" +
        new URLSearchParams({
          q: s.value,
          type: type.value,
          page: num,
          page_size: 10,
        }),
    );
    if (ticket !== seq || !result.isConnected) return;
    const candidates = p.list.filter((c) => c.id !== except);
    result.innerHTML =
      (candidates
        .map(
          (c) =>
            `<button type="button" data-target="${c.id}">${badge(c.type)}<span>${esc(c.name)}</span><small>${esc(labels[c.type])}</small></button>`,
        )
        .join("") || '<p class="muted">暂无可选资产</p>') +
      (p.total > 10
        ? `<div class="pickpages"><button type="button" data-step="-1" ${num === 1 ? "disabled" : ""}>上一页</button>${num}<button type="button" data-step="1" ${num * 10 >= p.total ? "disabled" : ""}>下一页</button></div>`
        : "");
  };
  result.onclick = (e) => {
    const item = e.target.closest("button");
    if (item?.dataset.step) {
      num += Number(item.dataset.step);
      safe(load)();
      return;
    }
    if (!item?.dataset.target) return;
    result.querySelector(".chosen")?.classList.remove("chosen");
    item.classList.add("chosen");
    onPick(
      Number(item.dataset.target),
      item.querySelector("span:nth-child(2)").textContent,
    );
  };
  type.onchange = () => {
    num = 1;
    safe(load)();
  };
  s.oninput = () => {
    num = 1;
    clearTimeout(targetTimer);
    targetTimer = setTimeout(safe(load), 200);
  };
  safe(load)();
}
function picker(type = "") {
  return `<div class="picker"><div class="pickfilter"><input class="target-search" type="search" aria-label="搜索目标资产" placeholder="按名称或 IP 搜索"><select aria-label="目标类型" class="target-type">${select({ "": "全部类型", ...labels }, type)}</select></div><div class="targets"></div></div>`;
}
async function relationChanged(c) {
  editor.close();
  await refresh();
  if (drawer.open) await detail(c.id, "relations");
  toast("资产关系已更新");
}
function addLink(c) {
  let id;
  modal(
    "添加关系",
    `<label>关系类型<select id="relation-kind">${select(Object.fromEntries(kinds.filter((k) => !k.src_type || k.src_type === c.type).map((k) => [k.code, k.name])), "belongs_to")}</select></label>
    <p class="hint">${esc(c.name)} → <strong id="chosen">请选择目标资产</strong></p>${picker(c.type === "cluster" ? "owner" : c.type === "owner" ? "" : "cluster")}`,
    async () => {
      if (!id) throw Error("请先选择目标资产");
      await api("cis/" + c.id + "/relations", "POST", {
        dst_ci_id: id,
        kind: $("#relation-kind").value,
      });
      await relationChanged(c);
    },
    "确认添加",
  );
  $("#relation-kind").onchange = (e) => {
    const target = kinds.find((k) => k.code === e.target.value)?.dst_type || "";
    const selector = $("#editor .target-type");
    id = 0;
    $("#chosen").textContent = "请选择目标资产";
    selector.value = target;
    selector.disabled = !!target;
    selector.onchange();
  };
  pickTarget((v, name) => {
    id = v;
    $("#chosen").textContent = name;
  }, c.id);
}
function unlink(id) {
  const c = selected,
    r = c.relations.find((r) => r.id === id);
  modal(
    "解除关系",
    `<p>确认解除「${esc(r.src.name)}」与「${esc(r.dst.name)}」的「${esc(kindLabel(r.kind))}」关系？两项资产均会保留。</p>`,
    async () => {
      await api(`cis/${r.src_ci_id}/relations/${id}`, "DELETE");
      await relationChanged(c);
    },
    "确认解除",
  );
}
function node(r, center = false, kind = "") {
  return btn(
    center ? "detail" : "focus",
    badge(r.type) +
      `<span><b>${esc(r.name)}</b><small>${kind ? esc(kindLabel(kind)) + " · " : ""}${esc(labels[r.type])}${nodeLabel(r) ? " · " + nodeLabel(r) : ""}</small></span>`,
    r.id,
    "node" + (center ? " focus" : ""),
  );
}
async function graph(seq) {
  if (!graphID) {
    const p = await api(
      "cis?page_size=1" +
        (types.some((t) => t.code === "cluster" && t.count)
          ? "&type=cluster"
          : ""),
    );
    graphID = p.list[0]?.id;
  }
  const c = graphID ? await api("cis/" + graphID) : null;
  if (viewSeq !== seq) return;
  const edges = (c?.relations || []).filter(
    (r) =>
      (!graphKind || r.kind === graphKind) &&
      (!graphType ||
        (r.dst_ci_id === c.id ? r.src.type : r.dst.type) === graphType),
  );
  const left = edges.filter((r) => r.dst_ci_id === c.id),
    right = edges.filter((r) => r.src_ci_id === c.id);
  function column(refs) {
    return refs.length
      ? refs
          .map(
            (r) =>
              `<div class="branch">${node(r.dst_ci_id === c.id ? r.src : r.dst, false, r.kind)}</div>`,
          )
          .join("")
      : '<span class="muted">暂无关联</span>';
  }
  main.innerHTML = `<div class="page-head"><h1>关系拓扑</h1><div class="actions">${c ? btn("exportgraph", "导出 JSON", c.id, "secondary") + btn("graphcsv", "导出 CSV", c.id, "secondary") + btn("addlink", icon("add") + "添加关系", c.id, "primary") : ""}</div></div>
 <div class="topology"><aside class="panel"><h2>定位资产</h2>${picker()}</aside><section class="panel canvas">
 ${
   !c
     ? empty("暂无资产，请先前往资产台账建档")
     : `<div class="graphbar"><select id="graph-kind" aria-label="筛选关系类型">${select({ "": "全部关系", ...Object.fromEntries(kinds.map((k) => [k.code, k.name])) }, graphKind)}</select><select id="graph-type" aria-label="筛选相邻模型">${select({ "": "全部模型", ...labels }, graphType)}</select> ${btn("detail", icon("graph", 15) + (canWrite() ? "管理关系" : "查看关系"), c.id, "link manage")}</div>
 <div class="scroll"><div class="graphlabels"><span>指向本资产 · ${left.length}</span><span>当前资产</span><span>本资产指向 · ${right.length}</span></div>
 <div class="tree"><div class="children">${column(left)}</div><div class="center ${left.length ? "hasleft" : ""} ${right.length ? "hasright" : ""}">${node(c, true)}</div><div class="parents">${column(right)}</div></div></div>`
 }
 </section></div>`;
  pickTarget((v) => goGraph(v));
  if (c) {
    $("#graph-kind").onchange = (e) => {
      graphKind = e.target.value;
      safe(refresh)();
    };
    $("#graph-type").onchange = (e) => {
      graphType = e.target.value;
      safe(refresh)();
    };
    $('[data-do="graphcsv"]').onclick = () => {
      const cell = (v) => {
        let x = String(v);
        if (/^[\s\u0000-\u001f]*[=+@-]/.test(x)) x = "'" + x;
        return '"' + x.replaceAll('"', '""') + '"';
      };
      const rows = [
        [
          "源编号",
          "源模型",
          "源名称",
          "关系",
          "目标编号",
          "目标模型",
          "目标名称",
        ],
        ...edges.map(({ src, dst, kind }) => [
          src.id,
          src.type,
          src.name,
          kind,
          dst.id,
          dst.type,
          dst.name,
        ]),
      ];
      downloadGraph(
        c.id,
        "csv",
        "text/csv;charset=utf-8",
        "\ufeff" + rows.map((r) => r.map(cell).join(",")).join("\r\n"),
      );
    };
    $('[data-do="exportgraph"]').onclick = () => {
      const graph = {
        id: c.id,
        name: c.name,
        type: c.type,
        ...(c.node_identity ? { node_identity: c.node_identity } : {}),
        relations: edges.map(({ src, dst, kind }) => ({ src, dst, kind })),
      };
      downloadGraph(
        c.id,
        "json",
        "application/json",
        JSON.stringify(graph, null, 2),
      );
    };
  }
}
function downloadGraph(id, extension, type, body) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(new Blob([body], { type }));
  link.download = `ark-graph-${id}.${extension}`;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}
function goGraph(id) {
  drawer.close();
  if (location.hash === "#/graph/" + id) return safe(refresh)();
  location.hash = "/graph/" + id;
}
async function showSync() {
  let batches = [],
    latestId = 0;
  if (sync.enabled && !me.demo) {
    try {
      for (let page = 1, more = true; more && page <= 20; page++) {
        const r = await api(`sync/batches?page=${page}&page_size=20`);
        const list = r.list || [];
        if (page === 1) batches = list.slice(0, 5);
        const pending = list.find((b) => !b.reverted_at);
        if (pending) {
          latestId = pending.id;
          if (!batches.some((b) => b.id === pending.id)) batches.push(pending);
        }
        more = list.length === 20 && page * 20 < (r.total || 0);
      }
    } catch {}
  }
  const batchList = batches.length
    ? `<h3>最近同步批次</h3>${batches
        .map(
          (b) =>
            `<div class="related"><span>#${b.id} · ${date(b.created_at)} · 新增 ${b.added} / 移除 ${b.removed}${b.reverted_at ? ` · 已于 ${date(b.reverted_at)} 撤回` : ""}</span>${b.id === latestId ? btn("revertbatch", "撤回本批", b.id, "subtle") : ""}</div>`,
        )
        .join(
          "",
        )}<p class="hint">撤回本批会移除该批同步生成的归属关系，并恢复被它替换的关系；人工记录和变更历史保留。</p>`
    : "";
  const stats = sync.finished_at
    ? `<p>上次同步 · ${date(sync.finished_at)}</p><p>新增 ${sync.created}　更新 ${sync.updated}　无变化 ${sync.unchanged}　跳过 ${sync.skipped}</p>`
    : "";
  modal(
    "同步主机",
    sync.enabled
      ? `<p>将从 Manage 拉取主机清单，保留手工备注、状态和归属。清单中缺失的主机会保留在台账中。</p>${stats}<p>${esc(sync.error)}</p>${batchList}`
      : me.demo
        ? "<p>当前为本机演示环境，已载入 24 台示例主机。演示模式不会连接真实 Manage 服务。</p>"
        : "<p>请在服务端配置 ARK_MANAGE_URL 和只读服务账号的 ARK_MANAGE_API_KEY，重启后启用同步。</p>",
    async () => {
      if (!sync.enabled) {
        editor.close();
        return;
      }
      $("#editor .primary").textContent = "同步中…";
      try {
        const r = await api("sync", "POST");
        editor.close();
        await refresh();
        toast(
          `同步完成，新增 ${r.created}，更新 ${r.updated}，跳过 ${r.skipped}`,
        );
      } finally {
        $("#editor .primary").textContent = "开始同步";
      }
    },
    sync.enabled ? "开始同步" : "知道了",
  );
}
function help() {
  modal(
    "使用 Ark CMDB",
    `<p>主机由 Manage 自动同步。集群、应用和负责人可以在资产台账中手工创建。</p><p>点击资产名称，在「关联关系」中添加归属。通常先为集群指定负责人，再把主机和应用分配给集群。</p><p>在关系拓扑中点击左右两侧节点，可以沿归属关系逐级查看。变更记录保留字段和归属的调整历史。</p>${me.demo ? "<p>演示数据仅供试用，重启服务后重置。</p>" : ""}`,
    () => editor.close(),
    "知道了",
  );
}
document.addEventListener(
  "click",
  safe(async (e) => {
    const b = e.target.closest("[data-do]");
    if (!b) return;
    const action = b.dataset.do,
      k = b.dataset.id,
      id = Number(k);
    switch (action) {
      case "mtype": {
        const code = $("#mt-code").value.trim();
        if (!code) throw Error("请填写模型 code");
        await api("ci-types", "POST", {
          code: code,
          name: $("#mt-name").value.trim(),
        });
        toast("模型已创建");
        await refresh();
        break;
      }
      case "mattr": {
        const payload = {
          type_code: $("#ma-type").value,
          key: $("#ma-key").value.trim(),
          label: $("#ma-label").value.trim(),
          value_type: $("#ma-vt").value,
          required: $("#ma-req").checked,
          searchable: $("#ma-search").checked,
          field_group: $("#ma-group").value.trim(),
        };
        const enums = splitValues($("#ma-enum").value);
        if (payload.value_type === "enum") payload.enum_values = enums;
        if (!payload.key) throw Error("请填写字段 key");
        await api("ci-attribute-defs", "POST", payload);
        toast("字段已保存并重建索引");
        await refresh();
        break;
      }
      case "meditattr":
        editDefinition(definitions.find((d) => d.id === id));
        break;
      case "mreset":
        editDefinition();
        break;
      case "mdelattr":
        if (!confirm("删除字段定义及搜索索引？原资产中的属性值将保留。"))
          return;
        await api("ci-attribute-defs/" + id, "DELETE");
        toast("字段已删除");
        await refresh();
        break;
      case "mrel": {
        const payload = {
          code: $("#mr-code").value.trim(),
          name: $("#mr-name").value.trim(),
          src_type: $("#mr-src").value,
          dst_type: $("#mr-dst").value,
          max_parents: Number($("#mr-max").value) || 0,
        };
        if (!payload.code) throw Error("请填写关系 code");
        await api("relation-kinds", "POST", payload);
        toast("关系类型已创建");
        await refresh();
        break;
      }
      case "msub": {
        const payload = {
          name: $("#ms-name").value.trim(),
          event_types: $("#ms-ev").value.trim() || "create,update",
          type_filter: $("#ms-type").value,
          url: $("#ms-url").value.trim(),
          secret: $("#ms-secret").value,
        };
        if (!payload.name || !payload.url) throw Error("请填写订阅名称与 URL");
        await api("subscriptions", "POST", payload);
        toast("订阅已创建");
        await refresh();
        break;
      }
      case "mdelsub":
        if (!confirm("确定删除此订阅并停止后续投递？")) return;
        await api("subscriptions/" + id, "DELETE");
        toast("订阅已删除");
        await refresh();
        break;
      case "close":
        b.closest("dialog").close();
        break;
      case "node-identity":
        filter = { ...emptyFilter(), type: "k8s_node", node_identity: k };
        location.hash = "#/assets";
        break;
      case "stale":
        filter = { ...emptyFilter(), freshness: "stale" };
        location.hash = "#/assets";
        break;
      case "type":
      case "all":
      case "pool":
        filter = {
          ...filter,
          type: action === "type" && filter.type !== k ? k : "",
          pool: action === "pool",
          node_identity: "",
          key: "",
          value: "",
          status: action === "pool" ? "" : filter.status,
        };
        page = 1;
        await refresh();
        break;
      case "clearattr":
        filter.key = "";
        filter.value = "";
        page = 1;
        await refresh();
        break;
      case "page":
        page = id;
        await refresh();
        break;
      case "detail":
        await detail(id, b.classList.contains("manage") ? "relations" : "info");
        break;
      case "edit":
      case "create":
        await edit(id);
        break;
      case "tab":
        await detail(selected.id, k);
        break;
      case "addlink":
        addLink(await api("cis/" + id));
        break;
      case "unlink":
        unlink(id);
        break;
      case "focus":
      case "graph":
        goGraph(id);
        break;
      case "sync":
        await showSync();
        break;
      case "revertbatch": {
        const r = await api(`sync/batches/${id}/revert`, "POST");
        editor.close();
        await refresh();
        toast(`已撤回同步批次 #${r.id}`);
        break;
      }
      case "reload":
        await refresh();
        break;
      case "help":
        help();
        break;
      case "reauthorize":
        await checkAccess(true);
        break;
      case "logout": {
        if (leaving) return;
        leaving = true;
        try {
          const r = await api("auth/logout", "POST");
          chooseProject("");
          resetView();
          me = null;
          location.replace(r.next);
        } catch (err) {
          leaving = false;
          throw err;
        }
        break;
      }
    }
  }),
);
document.addEventListener("input", (e) => {
  if (e.target.id === "search" || e.target.id === "attr-value") {
    filter[e.target.id === "search" ? "q" : "value"] = e.target.value;
    page = 1;
    clearTimeout(searchTimer);
    searchTimer = setTimeout(safe(list), 200);
  }
});
document.addEventListener(
  "change",
  safe(async (e) => {
    if (e.target.id === "project") {
      chooseProject(e.target.value);
      resetView();
      if (location.hash !== "#/assets") location.hash = "#/assets";
      else await navigate();
      return;
    }
    if (e.target.id === "attr-key") {
      filter.key = e.target.value;
      filter.value = "";
      page = 1;
      const field = $("#attr-value");
      field.value = "";
      field.disabled = !filter.key;
      field.focus();
      await list();
    }
    if (["status", "freshness", "node_identity"].includes(e.target.id)) {
      filter[e.target.id] = e.target.value;
      page = 1;
      await list();
    }
    if (e.target.id === "size") {
      perPage = Number(e.target.value);
      page = 1;
      await refresh();
    }
  }),
);
for (const d of [drawer, editor])
  d.addEventListener("click", (e) => {
    const box = d.getBoundingClientRect();
    if (
      e.target === d &&
      (e.clientX < box.left ||
        e.clientX > box.right ||
        e.clientY < box.top ||
        e.clientY > box.bottom)
    )
      d.close();
  });
window.addEventListener("hashchange", safe(navigate));
const recheck = safe(() => checkAccess());
window.addEventListener("focus", recheck);
window.addEventListener("pageshow", (e) => {
  if (e.persisted) recheck();
});
document.addEventListener("visibilitychange", recheck);
setInterval(recheck, 30000);
safe(navigate)();

// ---- 模型与订阅：受控 CI 类型 / 字段定义 / 关系类型 / 订阅 / 数据质量 ----
function editDefinition(def) {
  $("#ma-type").value = def?.type_code || types[0]?.code;
  $("#ma-key").value = def?.key || "";
  $("#ma-key").disabled = $("#ma-type").disabled = !!def;
  $("#ma-label").value = def?.label || "";
  $("#ma-group").value = def?.field_group || "";
  $("#ma-vt").value = def?.value_type || "string";
  $("#ma-enum").value = def?.enum_values?.join(", ") || "";
  $("#ma-req").checked = !!def?.required;
  $("#ma-search").checked = !!def?.searchable;
  $("#ma-vt").onchange();
  $("#ma-label").focus();
}
async function modelPage(seq) {
  const canEdit = globalView();
  const [subs, quality] = await Promise.all([
    canEdit ? api("subscriptions") : [],
    api("quality"),
  ]);
  if (seq !== viewSeq) return;
  const modelOptions = select(labels);
  const any = select({ "": "任意类型", ...labels });
  const name = (code) => esc(labels[code] || code || "任意");
  const table = (headers, rows, none) =>
    `<div class="scroll"><table><thead><tr>${headers.map((h) => `<th>${h}</th>`).join("")}</tr></thead><tbody>${rows.map((row) => `<tr>${row.map((value) => `<td>${value}</td>`).join("")}</tr>`).join("") || `<tr><td colspan="${headers.length}" class="muted">${none}</td></tr>`}</tbody></table></div>`;
  const panel = (title, hint, body, form) =>
    `<section class="panel model-panel"><div class="toolbar"><h2>${title}</h2><span class="muted">${hint}</span></div>${body}${canEdit ? `<div class="model-form">${form}</div>` : ""}</section>`;
  const input = (id, title, placeholder = "", len = 64, type = "text") =>
    `<label>${title}<input id="${id}" type="${type}" placeholder="${placeholder}" maxlength="${len}" ${type === "password" ? 'autocomplete="new-password"' : ""}></label>`;
  const dropdown = (id, title, options) =>
    `<label>${title}<select id="${id}">${options}</select></label>`;
  const checks = (id, title) =>
    `<label class="check"><input id="${id}" type="checkbox">${title}</label>`;
  const identities = quality.node_identities;
  const nodeStats =
    identities && Object.values(identities).some((n) => n > 0)
      ? `<p class="quality-summary">K8s 节点记录　${Object.entries(
          nodeIdentities,
        )
          .map(([id, label]) =>
            btn(
              "node-identity",
              `${label} ${esc(identities[id] ?? 0)} 项`,
              id,
              "link",
            ),
          )
          .join("　·　")}</p>`
      : "";
  const missing = Object.entries(quality.missing_required || {});
  const totalMissing = missing.reduce((n, [, count]) => n + count, 0);
  const metrics = [
    ["host", "资产总数", quality.total_cis],
    ["cluster", "未归属主机", quality.unassigned_hosts],
    ["owner", "无归属应用", quality.unowned_apps],
    ["app", "缺失必填项", totalMissing],
  ];
  main.innerHTML = `<div class="page-head"><h1>模型与订阅</h1><div class="actions">${btn("reload", icon("sync", 16) + "刷新", "", "secondary")}</div></div>
  <section class="cards model-cards">${metrics.map(([cls, title, count]) => `<div class="panel card ${cls}"><span>${title}</span><strong>${count}</strong></div>`).join("")}</section>
  <p class="quality-summary">孤立资产 ${quality.isolated_cis} 项　·　${btn("stale", `采集超期 ${quality.stale_discovered} 项`, "", "link")}　·　必填项缺失率 ${quality.required_total ? ((100 * totalMissing) / quality.required_total).toFixed(1) + "%" : "—"}</p>
  ${nodeStats}
  ${canEdit ? "" : '<p class="hint">数据质量按当前部门统计。模型、字段、关系和变更订阅由超级管理员在全局视图维护。</p>'}
  ${panel(
    "资产模型",
    "编码以小写字母开头，可包含数字和下划线",
    table(
      ["名称", "编码", "建档方式", "资产数"],
      types.map((t) => [
        name(t.code),
        esc(t.code),
        t.auto_sync ? "Manage 同步" : "手工建档",
        t.count,
      ]),
    ),
    input("mt-code", "模型编码", "如 service", 32) +
      input("mt-name", "模型名称", "如 业务服务") +
      btn("mtype", "新增模型", "", "primary"),
  )}
  ${panel(
    "字段定义",
    missing.length
      ? "待补全　" +
          missing.map(([key, num]) => esc(key) + " × " + num).join("、")
      : "启用筛选后，可在资产台账选择对应模型并按字段值查询",
    table(
      [
        "模型",
        "字段",
        "编码",
        "格式",
        "必填",
        "筛选",
        "分组",
        ...(canEdit ? ["操作"] : []),
      ],
      definitions.map((d) => [
        name(d.type_code),
        esc(d.label),
        esc(d.key),
        esc(fieldTypes[d.value_type]) +
          (d.enum_values?.length ? " · " + esc(d.enum_values.join(" / ")) : ""),
        d.required ? "是" : "—",
        d.searchable ? "是" : "—",
        esc(d.field_group || "—"),
        ...(canEdit
          ? [
              btn("meditattr", "编辑", d.id, "link") +
                btn("mdelattr", "删除", d.id, "subtle"),
            ]
          : []),
      ]),
      "尚未添加扩展字段",
    ),
    dropdown("ma-type", "所属模型", modelOptions) +
      input("ma-key", "字段编码", "如 cost_center") +
      input("ma-label", "显示名称", "如 成本中心", 128) +
      dropdown("ma-vt", "字段格式", select(fieldTypes)) +
      input("ma-enum", "枚举选项", "多个值用逗号分隔", 10000) +
      input("ma-group", "分组", "选填") +
      checks("ma-req", "必填") +
      checks("ma-search", "可筛选") +
      btn("mreset", "重置", "", "secondary") +
      btn("mattr", "保存字段", "", "primary"),
  )}
  ${panel(
    "关系类型",
    "仅“属于”计入归属统计，目标上限为 0 时不限制数量",
    table(
      ["关系", "编码", "源模型", "目标模型", "目标上限", "来源"],
      kinds.map((k) => [
        esc(k.name),
        esc(k.code),
        name(k.src_type),
        name(k.dst_type),
        k.max_parents || "不限",
        k.builtin ? "内置" : "自定义",
      ]),
    ),
    input("mr-code", "关系编码", "如 hosts", 32) +
      input("mr-name", "名称", "如 托管") +
      dropdown("mr-src", "源模型", any) +
      dropdown("mr-dst", "目标模型", any) +
      '<label>目标上限<input id="mr-max" type="number" min="0" value="0"></label>' +
      btn("mrel", "新增关系", "", "primary"),
  )}
  ${
    canEdit
      ? panel(
          "变更订阅",
          me.demo
            ? "演示环境仅投递至本机回环地址"
            : "支持公网 HTTPS 回调，接收方可按 Idempotency-Key 去重",
          table(
            [
              "名称",
              "事件",
              "模型",
              "回调地址",
              "投递成功 / 等待 / 失败",
              "状态",
              "操作",
            ],
            (subs || []).map((x) => [
              esc(x.name),
              esc(x.event_types),
              name(x.type_filter),
              esc(x.url),
              [x.delivered, x.pending, x.failed].join(" / "),
              x.enabled ? "启用" : "停用",
              btn("mdelsub", "删除", x.id, "subtle"),
            ]),
            "暂无变更订阅",
          ),
          input("ms-name", "订阅名称", "如 变更通知", 128) +
            dropdown(
              "ms-ev",
              "事件范围",
              select({
                "create,update": "新建和更新",
                "relation_add,relation_remove": "关系变化",
                "create,update,relation_add,relation_remove": "全部事件",
                create: "仅新建",
                update: "仅更新",
              }),
            ) +
            dropdown("ms-type", "模型", any) +
            input("ms-url", "回调地址", "https://…", 512, "url") +
            input(
              "ms-secret",
              "验证密钥",
              "可选，保存后不回显",
              128,
              "password",
            ) +
            btn("msub", "创建订阅", "", "primary"),
        )
      : ""
  }`;
  if (canEdit) {
    $("#ma-vt").onchange = () => {
      $("#ma-enum").closest("label").hidden = $("#ma-vt").value !== "enum";
    };
    $("#ma-vt").onchange();
  }
}
