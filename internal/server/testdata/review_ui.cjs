// Runs only with the reviewui build tag against the temporary Go test server.
const { JSDOM } = require("jsdom");
const assert = require("node:assert/strict");
const base = process.argv[2];
assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);

async function run(preview = false) {
  const login = await fetch(base + "/login", {
    method: "POST",
    redirect: "manual",
    body: new URLSearchParams({
      login: "review-test",
      password: "review-test-pass",
    }),
  });
  const cookie = login.headers
    .getSetCookie()
    .map((v) => v.split(";")[0])
    .join("; ");
  const req = (path, opts = {}) => {
    const target = new URL(path, base);
    assert.equal(target.origin, base);
    return fetch(target, { ...opts, headers: { ...opts.headers, cookie } });
  };
  const page = await req(preview ? "/projects/2/graph" : "/projects/1/graph");
  assert.equal(page.status, 200);
  const dom = new JSDOM(await page.text(), {
    url: page.url,
    runScripts: "outside-only",
  });
  const w = dom.window,
    d = w.document;
  try {
    w.fetch = req;
    w.confirm = () => true;
    w.scrollTo = () => {};
    w.TextDecoder = TextDecoder;
    w.HTMLDialogElement.prototype.showModal = function () {
      this.open = true;
    };
    w.HTMLDialogElement.prototype.close = function () {
      this.open = false;
      this.dispatchEvent(new w.Event("close"));
    };
    for (const script of d.querySelectorAll("script[src]")) {
      if (!/\/(reviews|pulls)\.js/.test(script.src)) continue;
      const res = await req(script.src);
      assert.equal(res.status, 200);
      w.eval(await res.text());
    }
    const root = d.querySelector("#flow");
    const modal = root.querySelector("dialog");
    const list = () => root.querySelector(":scope > .flow-list").textContent;
    const wait = async (test) => {
      const end = Date.now() + 3000;
      while (!test()) {
        if (Date.now() > end) throw Error(root.textContent.slice(-500));
        await new Promise((done) => setTimeout(done, 10));
      }
    };
    const click = async (name, container = modal.open ? modal : root) => {
      const btn = [...container.querySelectorAll("button")].find((b) =>
        b.textContent.trim().startsWith(name),
      );
      assert.ok(
        btn,
        "Missing " + name + " in " + container.textContent.slice(0, 500),
      );
      assert.ok(!btn.disabled);
      await btn.onclick();
      assert.equal(
        root.querySelector(".flow-toast.error")?.textContent,
        undefined,
      );
    };
    const input = (field, value) => {
      field.value = value;
      field.dispatchEvent(new w.Event("input", { bubbles: true }));
    };
    const tabs = [...d.querySelectorAll("#reviews > nav button")];
    assert.equal(tabs.length, 3);
    assert.equal(tabs[0].textContent.trim(), "Граф PR");
    assert.equal(tabs[1].textContent.trim(), "История файлов");
    const queueTab = tabs.find(tab => tab.textContent.trim().startsWith("Pull Requests"));
    assert.ok(queueTab, "missing Pull Requests view");
    queueTab.click();
    assert.equal(d.querySelector("#pr-board").hidden, false);
    await wait(() => list().includes("#32"));
    if (preview) {
      await click("Назначить проверяющего");
      const menu = root.querySelector(".flow-menu");
      const choices = () => menu.querySelectorAll(".flow-choice");
      assert.equal(choices().length, 3);
      assert.match(menu.textContent, /свободно 3 из 3/);
      assert.match(menu.textContent, /подключите токен GitHub/);
      assert.equal(menu.querySelector(".flow-choice button"), null);
      await click("Все подходящие", menu);
      assert.equal(choices().length, 6);
      const find = menu.querySelector("input[type=search]");
      input(find, "@anna");
      assert.equal(choices().length, 1);
      assert.match(choices()[0].textContent, /anna/);
      input(find, "");
      await click("Рекомендуемые", menu);
      assert.equal(choices().length, 3);
      return;
    }
    assert.ok(list().indexOf("#32") < list().indexOf("#33"));
    assert.doesNotMatch(list(), /Рекомендации/);
    assert.equal(root.querySelector(".flow-queue article").children.length, 3);
    assert.ok(!list().includes("#34"));
    const scope = () => root.querySelector(".flow-scope-trigger");
    const menuItems = () =>
      root.querySelectorAll(".flow-scope [role=menuitemradio]");
    const key = (key) =>
      d.activeElement.dispatchEvent(
        new w.KeyboardEvent("keydown", { key, bubbles: true }),
      );
    scope().click();
    assert.equal(scope().getAttribute("aria-expanded"), "true");
    assert.equal(menuItems()[0].getAttribute("aria-checked"), "true");
    assert.equal(
      menuItems()[1].querySelector(".flow-scope-count").textContent,
      "1",
    );
    key("ArrowDown");
    assert.equal(d.activeElement, menuItems()[1]);
    key("Escape");
    assert.equal(d.activeElement, scope());
    assert.equal(scope().getAttribute("aria-expanded"), "false");
    scope().click();
    d.body.click();
    assert.equal(scope().getAttribute("aria-expanded"), "false");
    scope().click();
    menuItems()[1].click();
    await wait(() => list().includes("#34"));
    assert.match(scope().textContent, /Черновики/);
    assert.equal(d.activeElement, scope());
    scope().click();
    menuItems()[0].click();
    await wait(() => list().includes("#32"));
    await click("Скрыть");
    await click("Отмена");
    assert.match(list(), /#32/);
    await click("Скрыть");
    await click("Скрыть PR");
    assert.doesNotMatch(list(), /#32/);
    assert.match(list(), /#33/);
    scope().click();
    assert.match(menuItems()[2].textContent, /Скрытые1/);
    menuItems()[2].click();
    await wait(() => list().includes("Восстановить"));
    assert.match(list(), /#32/);
    assert.doesNotMatch(list(), /#33/);
    await click("Восстановить");
    assert.match(list(), /Нет скрытых PR/);
    scope().click();
    menuItems()[0].click();
    await wait(() => list().includes("#32"));
    const search = root.querySelector("input[type=search]");
    input(search, "#33");
    search.form.requestSubmit();
    await wait(() => !list().includes("#32"));
    assert.match(list(), /#33/);
    await click("Проверенные");
    assert.match(list(), /Одобрено/);
    await click("Действующие");
    assert.equal(root.querySelector("input[type=search]").value, "#33");
    await click("Сбросить");
    assert.match(list(), /#32/);
    await click("Разработчики");
    const heading = modal.querySelector(".pr-dialog-header h2");
    assert.equal(heading.textContent, "Разработчики");
    assert.equal(heading.id, modal.getAttribute("aria-labelledby"));
    assert.ok(modal.classList.contains("flow-wide"));
    assert.ok(modal.querySelector(".pr-dialog-header button"));
    assert.ok(!modal.querySelector(".flow-panel").contains(heading));
    assert.equal(modal.querySelectorAll("tbody tr").length, 2);
    assert.equal(modal.querySelectorAll("progress").length, 4);
    const add = modal.querySelector(".flow-team-heading .btn-accent");
    assert.equal(add.textContent, "Добавить");
    await click("Добавить", modal.querySelector(".flow-report"));
    assert.equal(heading.textContent, "Добавить разработчика");
    assert.equal(modal.querySelector("input[type=file]"), null);
    const [name, login] = modal.querySelectorAll("input[required]");
    input(name, "Мария Орлова");
    input(login, "@maria");
    await click("Сохранить");
    assert.equal(heading.textContent, "Разработчики");
    assert.equal(modal.querySelectorAll("tbody tr").length, 3);
    assert.match(
      modal.querySelector(".flow-added").textContent,
      /Мария Орлова@maria/,
    );
    await click("Импортировать CSV");
    const file = modal.querySelector("input[type=file]");
    const csv =
      "name;github_username;telegram_username\nАлександр;alex;@alex\nДубль;ALEX;@duplicate\nКороткая;строка\n";
    Object.defineProperty(file, "files", {
      value: [
        { arrayBuffer: async () => new TextEncoder().encode(csv).buffer },
      ],
    });
    await click("Предпросмотр");
    assert.match(modal.textContent, /Дубликат/);
    assert.match(modal.textContent, /количество полей/);
    await click("Подтвердить импорт");
    await click("Закрыть");
    await click("Настройки");
    assert.ok(!modal.classList.contains("flow-wide"));
    assert.match(heading.textContent, /Настройки/);
    assert.match(modal.textContent, /Рабочее время/);
    await click("Сохранить");
    await click("Назначить проверяющего");
    const trigger = root.querySelector(".flow-picker > button");
    const menu = () => trigger.nextElementSibling;
    assert.ok(!modal.open);
    assert.equal(trigger.getAttribute("aria-expanded"), "true");
    assert.match(menu().textContent, /Александр/);
    assert.equal(menu().querySelectorAll(".flow-choice").length, 1);
    d.dispatchEvent(new w.KeyboardEvent("keydown", { key: "Escape" }));
    assert.equal(menu(), null);
    assert.equal(d.activeElement, trigger);
    await trigger.onclick();
    d.body.click();
    assert.equal(menu(), null);
    await trigger.onclick();
    await trigger.onclick();
    assert.equal(menu(), null);
    await trigger.onclick();
    menu().querySelector("summary").click();
    assert.match(menu().textContent, /компетенции/);
    await click("Назначить @alex", menu());
    await click("На проверке");
    assert.match(list(), /Осталось/);
    assert.match(list(), /Telegram не подключён/);
    await click("Подробнее");
    assert.match(modal.textContent, /Назначен @alex/);
    await click("Закрыть");
    await click("Разработчики");
    const status = modal.querySelector('[aria-label="Статус @alex"]');
    input(status, "vacation");
    status.dispatchEvent(new w.Event("change"));
    assert.match(modal.textContent, /активных ревью/);
    await click("Вернуть PR в очередь");
    await click("Снять назначение");
    await click("Сохранить");
    await click("Действующие");
    assert.doesNotMatch(list(), /Недоступен в срок проверки/);
    await click("Назначить проверяющего");
    assert.match(
      root.querySelector(".flow-menu").textContent,
      /Нет доступных проверяющих/,
    );
    assert.match(
      root.querySelector(".flow-menu").textContent,
      /Недоступен в срок проверки/,
    );
    assert.equal(root.querySelector(".flow-choice"), null);
    assert.ok(!modal.open);
    assert.match(list(), /#32/);
  } finally {
    w.close();
  }
}
run()
  .then(() => run(true))
  .catch((err) => {
    console.error(err);
    process.exitCode = 1;
  });
