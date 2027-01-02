// Run against a fresh local -demo process only. Requires @playwright/test and
// Chromium (set BROWSER_CHANNEL=chrome to use a locally installed Chrome).
const { chromium, expect } = require("@playwright/test");
const { spawn } = require("node:child_process");
const { createServer } = require("node:http");
const { once } = require("node:events");
const { setTimeout: delay } = require("node:timers/promises");

async function smoke() {
  const received = [];
  const errors = [];
  const events = createServer(async (req, res) => {
    let body = "";
    for await (const data of req) body += data;
    received.push({
      key: req.headers["idempotency-key"],
      event: req.headers["x-ark-event"],
      body: JSON.parse(body),
    });
    res.end();
  });
  events.listen(0, "127.0.0.1");
  await once(events, "listening");
  const sock = createServer();
  sock.listen(0, "127.0.0.1");
  await once(sock, "listening");
  const addr = "127.0.0.1:" + sock.address().port;
  await new Promise((resolve) => sock.close(resolve));
  const base = "http://" + addr;
  const child = spawn(process.argv[2] || "./ark", ["-demo"], {
    env: { ...process.env, ARK_ADDR: addr },
    stdio: ["ignore", "ignore", "inherit"],
  });
  let browser, page;
  try {
    for (let i = 0; i < 100; i++) {
      if (child.exitCode !== null) throw Error("Ark startup failed");
      if (
        await fetch(base + "/readyz")
          .then((x) => x.ok)
          .catch(() => false)
      )
        break;
      await delay(100);
    }
    browser = await chromium.launch({
      channel: process.env.BROWSER_CHANNEL,
      headless: true,
    });
    page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
    page.setDefaultTimeout(8000);
    page.on("pageerror", (e) => errors.push(String(e)));
    page.on("response", (r) => {
      if (r.status() >= 400) errors.push(r.status() + " " + r.url());
    });
    const at = (s) => page.locator(s);
    const doAction = (action) =>
      at('[data-do="' + action + '"]')
        .first()
        .click();
    await page.goto(base + "/#/model");
    await expect(at(".demo")).toBeVisible();
    await expect(at(".quality-summary [data-do=stale]")).toHaveText(
      "采集超期 1 项",
    );
    await doAction("stale");
    await expect(at("#freshness")).toHaveValue("stale");
    await expect(at("#results tbody tr")).toHaveCount(1);
    await expect(at("#results .entity")).toContainText("gateway-01");
    await expect(at("#results .pill")).toHaveText("在用");
    await expect(at(".source .overdue")).toBeVisible();
    await at("#results .entity").click();
    await expect(at("#drawer")).toContainText("采集超期（超过两个同步周期）");
    await at("#drawer [data-do=close]").click();
    for (const width of [1440, 820, 390, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await expect(at("#freshness")).toBeInViewport();
      await expect(at("#status")).toBeInViewport();
      if (width <= 390)
        await expect(at(".mobile-source .overdue")).toBeVisible();
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth),
      ).toBeLessThanOrEqual(width);
      if (process.env.ARK_SCREEN)
        await page.screenshot({
          path: process.env.ARK_SCREEN + "-age-" + width + ".png",
          fullPage: true,
        });
    }
    await page.setViewportSize({ width: 1440, height: 960 });
    await at("#status").selectOption("retired");
    await expect(at("#results")).toContainText("暂无符合筛选条件的资产");
    await at("#freshness").selectOption("fresh");
    await expect(at("#results .pill")).toHaveText("已退役");
    await at("#status").selectOption("");
    await expect(at("#results footer")).toContainText("共 25 条");
    await at("#freshness").selectOption("manual");
    await expect(at("#results footer")).toContainText("共 15 条");
    await at("#search").fill("订单中心");
    await expect(at("#results footer")).toContainText("共 1 条");
    await at('nav [href="#/model"]').click();
    await doAction("stale");
    await expect(at("#search")).toHaveValue("");
    await expect(at("#results .entity")).toContainText("gateway-01");
    await at("#freshness").selectOption("");
    await expect(at("#results footer")).toContainText("共 41 条");
    await at('nav [href="#/model"]').click();
    const identityCount = (key) =>
      at(`.quality-summary [data-do=node-identity][data-id=${key}]`);
    await expect(identityCount("node_uid")).toHaveText("节点 UID 1 项");
    await expect(identityCount("unknown")).toHaveText("标识待核实 0 项");
    await expect(identityCount("host_reference")).toHaveText("主机标识 1 项");
    await identityCount("host_reference").click();
    await expect(at("#node_identity")).toHaveValue("host_reference");
    await expect(at("#freshness")).toHaveValue("");
    await expect(at("#results tbody tr")).toHaveCount(1);
    await expect(at("#results .facts")).toHaveText("主机标识");
    await expect(at("#results .entity")).toContainText("compute-01");
    await expect(at("[data-do=type][data-id=k8s_node]")).toContainText(
      "K8s 节点记录",
    );
    for (const width of [1440, 820, 390, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await at("#node_identity").scrollIntoViewIfNeeded();
      await expect(at("#node_identity")).toBeInViewport();
      await expect(at("#results .facts")).toBeVisible();
      for (const kind of ["k8s_node", "k8s_pod"]) {
        const card = at(`[data-do=type][data-id=${kind}]`);
        const label = await card.locator("span").boundingBox();
        const art = await card.locator(".art").boundingBox();
        expect(
          label.x + label.width <= art.x || label.y + label.height <= art.y,
        ).toBeTruthy();
      }
      await expect(
        at(".inventory .toolbar .tabs [data-do=pool] small"),
      ).toBeInViewport();
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth),
      ).toBeLessThanOrEqual(width);
      if (process.env.ARK_SCREEN)
        await page.screenshot({
          path: process.env.ARK_SCREEN + "-node-" + width + ".png",
          fullPage: true,
        });
    }
    await at("#results .entity").click();
    await expect(at("#drawer")).toContainText("主机标识（上游未提供节点 UID）");
    await expect(at("#drawer")).toContainText("来源标识");
    await expect(at("#drawer")).toContainText("k8snode-demo-host-02");
    await at("#drawer [data-do=close]").click();
    await page.setViewportSize({ width: 1440, height: 960 });
    await at("#node_identity").selectOption("node_uid");
    await expect(at("#results .facts")).toHaveText("节点 UID");
    await at("#results .entity").click();
    await expect(at("#drawer")).toContainText("节点 UID（由上游上报）");
    await expect(at("#drawer")).toContainText("demo-node-uid-03");
    await at("#drawer [data-do=graph]").click();
    await expect(at(".node.focus")).toContainText("K8s 节点记录 · 节点 UID");
    const [nodeExport] = await Promise.all([
      page.waitForEvent("download"),
      doAction("exportgraph"),
    ]);
    const nodeGraph = JSON.parse(
      require("node:fs").readFileSync(await nodeExport.path(), "utf8"),
    );
    expect(nodeGraph.node_identity).toEqual("node_uid");
    await at('nav [href="#/assets"]').click();
    await expect(at("#node_identity")).toHaveValue("node_uid");
    await at("#freshness").selectOption("stale");
    await expect(at("#results")).toContainText("暂无符合筛选条件的资产");
    await at("#freshness").selectOption("");
    await expect(at("#results footer")).toContainText("共 1 条");
    await at("#node_identity").selectOption("unknown");
    await expect(at("#results")).toContainText("暂无符合筛选条件的资产");
    await at("#node_identity").selectOption("");
    await expect(at("#results footer")).toContainText("共 2 条");
    await at("#node_identity").selectOption("host_reference");
    await expect(at("#results footer")).toContainText("共 1 条");
    await at("[data-do=type][data-id=host]").click();
    await expect(at("#node_identity")).toHaveCount(0);
    await expect(at("#results footer")).toContainText("共 24 条");
    await doAction("all");
    await expect(at("#results footer")).toContainText("共 41 条");
    await at('nav [href="#/model"]').click();
    await at("#mt-code").fill("service");
    await at("#mt-name").fill("业务服务 <v1>");
    await doAction("mtype");
    await expect(at("main")).toContainText("业务服务 <v1>");
    for (const [key, label, kind] of [
      ["cost_center", "成本中心", "string"],
      ["tier", "分级", "enum"],
      ["quota", "配额", "number"],
      ["groups", "标签", "tags"],
      ["expires", "到期日", "date"],
      ["related", "引用", "ref"],
    ]) {
      await at("#ma-type").selectOption("service");
      await at("#ma-key").fill(key);
      await at("#ma-label").fill(label);
      await at("#ma-vt").selectOption(kind);
      if (kind === "enum") await at("#ma-enum").fill("核心,普通");
      await at("#ma-req").check();
      await at("#ma-search").check();
      await doAction("mattr");
      await expect(at("tbody").filter({ hasText: key }).first()).toBeVisible();
    }
    await at("#ms-name").fill("测试通知");
    await at("#ms-url").fill("http://127.0.0.1:" + events.address().port);
    await at("#ms-ev").selectOption(
      "create,update,relation_add,relation_remove",
    );
    await at("#ms-type").selectOption("service");
    await doAction("msub");
    await expect(at("main")).toContainText("测试通知");
    if (process.env.ARK_SCREEN)
      await page.screenshot({
        path: process.env.ARK_SCREEN + "-model.png",
        fullPage: true,
      });
    await at('nav [href="#/assets"]').click();
    await at("[data-do=type][data-id=service]").click();
    await expect(at("[data-id=service][aria-pressed=true]")).toBeVisible();
    await doAction("create");
    const attr = (name) => at('#editor [name="' + name + '"]');
    await attr("name").fill("订单服务");
    await attr("cost_center").fill("研发");
    await attr("tier").selectOption("核心");
    await attr("quota").fill("0");
    await attr("groups").fill("云端,生产");
    await attr("expires").fill("2030-04-15");
    await attr("related").fill("1");
    await at("#editor .primary").click();
    await expect(at("#drawer")).toContainText("研发");
    const id = await at("#drawer [data-do=edit]").getAttribute("data-id");
    await at("#drawer [data-do=edit]").click();
    await expect(attr("quota")).toHaveValue("0");
    await expect(attr("groups")).toHaveValue("云端, 生产");
    await attr("cost_center").fill("财务");
    await at("#editor .primary").click();
    await expect(at("#drawer")).toContainText("财务");
    await at("#drawer [data-do=close]").click();
    await at("#attr-key").selectOption("cost_center");
    await at("#attr-value").fill("研发");
    await expect(at("#results")).toContainText("暂无符合筛选条件的资产");
    await at("#attr-value").fill("财务");
    await expect(at("#results")).toContainText("订单服务");
    await at("#results .entity").first().click();
    await at("#drawer [data-id=relations]").click();
    await doAction("addlink");
    await at("#relation-kind").selectOption("depends_on");
    await at("#editor [data-target]").first().click();
    await at("#editor .primary").click();
    await expect(at("#drawer .related")).toContainText("依赖");
    await at("#drawer [data-do=graph]").click();
    await at("#graph-kind").selectOption("depends_on");
    await expect(at(".parents .node")).toContainText("依赖");
    const [dl] = await Promise.all([
      page.waitForEvent("download"),
      doAction("exportgraph"),
    ]);
    const exportGraph = JSON.parse(
      require("node:fs").readFileSync(await dl.path(), "utf8"),
    );
    expect(exportGraph.id).toEqual(Number(id));
    expect(exportGraph.relations[0].kind).toEqual("depends_on");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(base + "/#/model");
    await expect(at("#mt-code")).toBeVisible();
    expect(
      await page.evaluate(() => document.body.scrollWidth),
    ).toBeLessThanOrEqual(390);
    await expect.poll(() => received.length, { timeout: 16000 }).toEqual(3);
    expect(new Set(received.map((x) => x.key)).size).toBe(3);
    expect(received.map((x) => x.event)).toEqual([
      "create",
      "update",
      "relation_add",
    ]);
    expect(JSON.stringify(received)).not.toContain("财务");
    expect(errors).toEqual([]);
    console.log(
      "PASS / node identity, freshness, 6 field types, edits, search, relationships, export, mobile, webhook",
      received.map((x) => x.event),
    );
  } catch (err) {
    console.error(
      errors,
      await page?.locator("#toast, #editor .error").allTextContents(),
    );
    if (page && process.env.ARK_SCREEN)
      await page.screenshot({ path: process.env.ARK_SCREEN + "-error.png" });
    throw err;
  } finally {
    await browser?.close();
    child.kill("SIGTERM");
    events.close();
  }
}
smoke().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
