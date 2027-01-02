(() => {
  const root = document.querySelector("#flow"),
    url = root.dataset.url,
    csrf = root.closest("#reviews").dataset.csrf;
  const el = (p, tag, text, cls) => {
    let n = document.createElement(tag);
    if (text != null) n.textContent = text;
    if (cls) n.className = cls;
    p.append(n);
    return n;
  };
  const div = (p, cls = "pr-flex") => el(p, "div", null, cls),
    small = (p, t) => el(p, "small", t),
    box = (p) => div(p, "pr-box");
  function button(p, t, fn, cls = "btn btn-outline") {
    let b = el(p, "button", t, cls);
    b.type = "button";
    b.onclick = async () => {
      b.disabled = true;
      try {
        await fn();
      } catch (e) {
        toast(e.message, true);
      } finally {
        b.disabled = false;
      }
    };
    return b;
  }
  const primary = (p, t, fn) => button(p, t, fn, "btn btn-accent");
  const anchor = (p, text, href) => {
    if (!/^https?:\/\//.test(href)) return el(p, "b", text);
    let a = el(p, "a", text);
    a.href = href;
    a.target = "_blank";
    a.rel = "noopener noreferrer";
    return a;
  };
  function field(p, label, obj, key, type = "text", opts) {
    let wrap = el(p, "label", label),
      n = el(wrap, opts ? "select" : "input");
    if (opts) for (let [k, v] of Object.entries(opts)) n.add(new Option(v, k));
    else n.type = type;
    if (type === "number") n.step = "any";
    if (!label) n.setAttribute("aria-label", key);
    if (type === "checkbox") n.checked = !!obj[key];
    else n.value = obj[key] ?? "";
    n.oninput = () => {
      obj[key] =
        type === "checkbox"
          ? n.checked
          : type === "number"
            ? Number(n.value)
            : n.value;
    };
    return n;
  }
  const statuses = {
    active: "🟢 Активен",
    vacation: "🟡 В отпуске",
    sick: "🟠 На больничном",
    trip: "🔵 В командировке",
    away: "⚪ Недоступен",
    out: "🟣 Не участвует",
    fired: "🔴 Уволен",
  };
  const results = {
    approved: "Одобрено",
    changes: "Запрошены изменения",
    review: "Комментарий",
    cancelled: "Отменено",
    dismissed: "Отозвано",
  };
  const tabs = {
    queue: "Действующие",
    active: "На проверке",
    done: "Проверенные",
  };
  const date = (t) =>
    !t || t.startsWith("0001")
      ? "—"
      : new Date(t).toLocaleString("ru", {
          dateStyle: "short",
          timeStyle: "short",
        });
  const duration = (t) => {
    let m = Math.ceil(Math.abs(t) / 60000);
    return (
      (m >= 1440 ? Math.floor(m / 1440) + " д " : "") +
      Math.floor((m % 1440) / 60) +
      " ч " +
      (m % 60) +
      " мин"
    );
  };
  const modal = el(root, "dialog", null, "flow-modal"),
    modalHeader = div(modal, "pr-dialog-header"),
    modalTitle = el(modalHeader, "h2"),
    panel = div(modal, "flow-panel");
  modalTitle.id = "flow-title";
  button(modalHeader, "Закрыть", () => modal.close());
  function open(t) {
    panel.replaceChildren();
    modalTitle.textContent = t;
    modal.classList.remove("flow-wide");
    if (!modal.open) modal.showModal();
    panel.scrollTop = 0;
    return panel;
  }
  modal.addEventListener("close", () => {
    if (!modal.open) panel.replaceChildren();
  });
  function toast(t, err = false) {
    root.querySelectorAll(".flow-toast").forEach((v) => v.remove());
    let n = el(
      modal.open ? modal : root,
      "div",
      t,
      "flow-toast" + (err ? " error" : ""),
    );
    n.role = "status";
    setTimeout(() => n.remove(), 5500);
  }
  const head = div(root, "pr-bar"),
    nav = el(root, "nav", null, "pr-tabs"),
    notice = div(root, "flow-notice"),
    filters = el(root, "form", null, "flow-filters"),
    list = div(root, "flow-list");
  nav.setAttribute("aria-label", "Статусы Pull Requests");
  modal.setAttribute("aria-labelledby", "flow-title");
  list.setAttribute("aria-live", "polite");
  const key = "reviews:" + url;
  const tabKey = (tab) =>
    tab === "draft" || tab === "hidden"
      ? "queue"
      : tab === "archive"
        ? "done"
        : tab;
  // Only read known filters. Never allow storage to supply actions or identities.
  function restore(tab) {
    try {
      tab ||= localStorage.getItem(key + ":tab") || "queue";
      if (!Object.hasOwn(tabs, tab)) tab = "queue";
      const saved = JSON.parse(localStorage.getItem(key + ":" + tab) || "{}");
      const next = { Tab: tab };
      if (saved.Tab !== "hidden" && tabKey(saved.Tab) === tab)
        next.Tab = saved.Tab;
      for (const name of [
        "Search",
        "Author",
        "Repo",
        "Status",
        "Language",
        "Complexity",
        "Deadline",
        "Reviewer",
      ])
        if (typeof saved[name] === "string") next[name] = saved[name];
      for (const name of ["Age", "Page"])
        if (Number.isSafeInteger(saved[name]) && saved[name] >= 0)
          next[name] = saved[name];
      return next;
    } catch {
      return { Tab: tab || "queue" };
    }
  }
  let q = restore(),
    board,
    admin,
    dev,
    seq = 0,
    expanded = false,
    editing = false;
  async function api(body) {
    const res = await fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
      body: JSON.stringify(body),
    });
    const data = await res.json().catch(() => null);
    if (!res.ok || !data)
      throw Error(
        data?.error ||
          (res.status === 413
            ? "Файл превышает допустимый размер"
            : "Не удалось загрузить данные. Проверьте подключение и вход в TeamPulse."),
      );
    return data;
  }
  async function mutate(data, stay = false) {
    let res;
    try {
      res = await api(data);
    } catch (e) {
      if (["assign", "cancel", "auto_assign"].includes(data.Action)) {
        modal.close();
        await load();
      }
      throw e;
    }
    if (!stay) modal.close();
    await load();
    const messages = {
      assign: "Проверяющий назначен",
      cancel: "Назначение отменено",
      extend: "Срок продлён",
      deadline: "Дедлайн изменён",
      remind: "Напоминание запрошено",
    };
    toast(res.Message || messages[data.Action] || "Изменения сохранены");
    return res;
  }
  async function load() {
    closePicker();
    const id = ++seq;
    editing = false;
    try {
      localStorage.setItem(key + ":tab", tabKey(q.Tab));
      if (q.Tab !== "hidden")
        localStorage.setItem(key + ":" + tabKey(q.Tab), JSON.stringify(q));
    } catch {}
    if (!board) {
      list.replaceChildren();
      el(list, "p", "Загрузка очереди…", "flow-skeleton");
    }
    list.setAttribute("aria-busy", "true");
    try {
      const b = await api({ ...q, View: "list" });
      if (id !== seq) return;
      if (board && b.AutoAssign && board.Counts.active !== b.Counts.active)
        root.dispatchEvent(new Event("reviewassignments"));
      board = b;
      admin = b.Role === "admin";
      dev = b.Role === "developer";
      if (!admin && q.Tab === "hidden") {
        q = { Tab: dev ? "active" : "queue" };
        return load();
      }
      if (dev && !["active", "done"].includes(q.Tab)) {
        q = { Tab: "active" };
        return load();
      }
      if (!b.Rows?.length && q.Page > 0) {
        q.Page = 0;
        return load();
      }
      const restoreScope = filters.querySelector(".flow-scope-trigger:focus");
      render();
      if (restoreScope)
        filters
          .querySelector(".flow-scope-trigger")
          ?.focus({ preventScroll: true });
    } catch (e) {
      if (id !== seq) return;
      list.replaceChildren();
      el(list, "p", e.message, "alert err");
      button(list, "Повторить", load);
    } finally {
      if (id === seq) list.removeAttribute("aria-busy");
    }
  }
  async function sync(iid = 0) {
    if (Date.parse(board.RetryAt) > Date.now())
      throw Error("Лимит GitHub API до " + date(board.RetryAt));
    toast(iid ? "Обновляю PR #" + iid + "…" : "Обновляю список PR…");
    try {
      await api({ Action: "sync", IID: iid });
      toast("Синхронизация завершена");
    } finally {
      modal.close();
      await load();
    }
  }
  function avatar(p, login, name) {
    let initials = (name || login || "?")
      .trim()
      .split(/\s+/)
      .slice(0, 2)
      .map((v) => Array.from(v)[0])
      .join("")
      .toUpperCase();
    const a = el(p, "span", initials, "pr-avatar");
    a.title = name || login;
    a.setAttribute("aria-hidden", "true");
  }
  function autoAssignSwitch(b) {
    const toggle = button(
      head,
      null,
      async () => {
        try {
          await mutate({ Action: "auto_assign", Enabled: !b.AutoAssign });
        } finally {
          head.querySelector(".flow-auto")?.focus({ preventScroll: true });
        }
      },
      "flow-auto",
    );
    toggle.setAttribute("role", "switch");
    toggle.setAttribute("aria-checked", String(b.AutoAssign));
    toggle.title =
      "Сначала старые PR. Учитываются опыт работы с файлами и нагрузка разработчиков. При выключении назначения сохранятся.";
    const label = el(toggle, "span", "Автоназначение");
    small(label, b.GitHub ? "Запросы в GitHub" : "Только в TeamPulse");
    el(toggle, "span", null, "flow-track");
  }
  function render() {
    const b = board;
    for (const block of [head, nav, notice, filters, list])
      block.replaceChildren();
    const summary = div(head, "flow-summary");
    const repo = b.Repo.replace(/^https:\/\/github\.com\//i, "").replace(
      /\.git\/?$/,
      "",
    );
    if (b.GitHub) anchor(summary, repo, b.Repo);
    else el(summary, "strong", repo || b.Name || "Code Review");
    small(summary, "Синхронизация · " + date(b.Updated));
    if (admin) autoAssignSwitch(b);
    button(head, dev ? "Моя статистика" : "Разработчики", people);
    if (admin) {
      button(head, "Настройки", settings);
      primary(head, "Обновить PR", () => sync());
    }
    const count = document.querySelector("#pr-count");
    if (count)
      count.textContent = (b.Counts.queue || 0) + (b.Counts.active || 0);
    for (const [k, t] of Object.entries(tabs)) {
      if (dev && k === "queue") continue;
      const n = button(
        nav,
        t + " ",
        () => {
          q = restore(k);
          if (dev) q.Tab = k;
          expanded = false;
          return load();
        },
        "",
      );
      el(n, "b", b.Counts[k] || 0);
      n.setAttribute("aria-pressed", tabKey(q.Tab) === k);
    }
    if (!dev) {
      const messages = [];
      if (b.Incomplete)
        messages.push("Неполные данные у " + b.Incomplete + " PR");
      if (Date.parse(b.RetryAt) > Date.now())
        messages.push("Лимит GitHub API до " + date(b.RetryAt));
      if (b.Warning) messages.push(b.Warning);
      if (admin && b.AutoAssign && !Object.values(b.People).some((w) => w.Saved))
        messages.push(
          "Для автоназначения сохраните профили участников в разделе «Разработчики»",
        );
      if (b.GitHub && !b.Publish && !b.Warning)
        messages.push(
          "Для назначения требуется токен GitHub в настройках проекта",
        );
      if (messages.length)
        el(notice, "p", messages.join(" · "), "flow-warning");
    }
    const mode = q.Tab;
    renderFilters(mode);
    if (!b.Rows?.length) {
      const empty = div(list, "flow-empty");
      el(
        empty,
        "strong",
        {
          queue: "Нет PR для распределения",
          active: "Нет активных назначений",
          done: "Завершённых проверок пока нет",
          draft: "Нет черновиков",
          hidden: "Нет скрытых PR",
          archive: "Архив пуст",
        }[mode],
      );
      small(
        empty,
        hasFilters()
          ? "Измените поиск или сбросьте фильтры."
          : mode === "hidden"
            ? "Здесь появятся PR, которые вы уберёте из списка."
            : mode === "queue" && admin
              ? "Обновите PR, чтобы загрузить изменения из репозитория."
              : "Новые записи появятся после синхронизации.",
      );
      if (hasFilters()) button(empty, "Сбросить фильтры", resetFilters);
      return;
    }
    const queue = mode === "queue" || mode === "hidden";
    list.classList.toggle("flow-queue", queue);
    const heading = div(list, "pr-row flow-columns");
    el(heading, "span", "Pull Request");
    el(heading, "span", "Изменения");
    if (!queue)
      el(
        heading,
        "span",
        mode === "active" ? "Проверяющий и срок" : "Результат",
      );
    el(heading, "span", "");
    for (const r of b.Rows) {
      const row = el(list, "article", null, "pr-row"),
        info = div(row, "flow-info"),
        s = r.Size;
      anchor(info, "#" + r.IID + " " + r.Title, r.URL).title = repo;
      const author = small(info, "");
      avatar(author, r.Author);
      author.append("@" + (r.Author || "—") + " · " + date(r.Created));
      const dirs = (s.Modules || []).map((x) => (x === "." ? "Корень" : x));
      if (dirs.length)
        small(
          info,
          dirs.slice(0, 2).join(" · ") +
            (dirs.length > 2 ? " +" + (dirs.length - 2) : ""),
        ).title = dirs.join(", ");
      if (mode === "queue")
        small(info, "Ожидает " + duration(Date.now() - Date.parse(r.Created)));
      if (mode === "hidden") small(info, "Скрыт " + date(r.HiddenAt));
      const stats = div(row, "flow-info");
      if (s.Label !== "?") {
        el(stats, "span", s.Label + " · " + s.Units + " ед.", "pr-tag").title =
          s.Points +
          " баллов сложности · расчёт по " +
          s.Files +
          " из " +
          s.TotalFiles +
          " файлов, без сгенерированных файлов и зависимостей";
        const diff = small(stats, s.TotalFiles + " файл. · ");
        el(diff, "span", "+" + s.TotalAdded, "flow-plus");
        el(diff, "span", " −" + s.TotalDeleted, "flow-minus");
        small(
          stats,
          (s.Languages || []).slice(0, 3).join(", ") || "Нет данных",
        ).title = (s.Languages || []).join(", ");
      } else small(stats, "Файлы загружаются");
      const who = queue ? stats : div(row, "flow-info");
      if (r.Confirming) el(who, "span", "Сверка с GitHub", "pr-tag attention");
      else if (r.NeedsSync)
        el(who, "span", "Неполные данные", "pr-tag attention");
      if (!queue) {
        for (const team of r.Teams || [])
          small(who, "Команда GitHub · " + team);
        for (const x of r.Cycles || []) cycle(who, x);
        if (mode === "archive")
          small(
            who,
            r.State === "merged" ? "Объединён без ревью" : "Закрыт без ревью",
          );
        if (mode === "draft") small(who, "Черновик");
      }
      const bar = div(row, "flow-row-actions");
      const chooseReady = mode === "queue" && !r.Confirming && !r.NeedsSync;
      if (chooseReady) reviewerPicker(bar, r);
      const links = div(bar, "pr-flex flow-row-links");
      button(links, "Подробнее", () => detail(r), "pr-text");
      if (admin && !r.Confirming) {
        if (mode === "hidden")
          button(links, "Восстановить", () => visibility(r, true), "pr-text");
        else button(links, "Скрыть", () => confirmHide(r), "pr-text flow-hide");
      }
      if (admin && b.GitHub && (r.NeedsSync || r.Confirming))
        button(bar, "Обновить #" + r.IID, () => sync(r.IID), "pr-text");
    }
    const pager = div(list, "pr-flex flow-pager");
    const page = (q.Page || 0) + 1;
    if (page > 1) button(pager, "← Назад", () => goPage(page - 2));
    if (b.Total > 25)
      small(pager, "Страница " + page + " из " + Math.ceil(b.Total / 25));
    if (page * 25 < b.Total) button(pager, "Далее →", () => goPage(page));
  }
  async function goPage(Page) {
    q.Page = Page;
    await load();
    nav.scrollIntoView?.({ block: "start" });
  }
  function hasFilters() {
    return Object.entries(q).some(
      ([k, v]) => !["Tab", "Page"].includes(k) && v,
    );
  }
  function resetFilters() {
    q = { Tab: q.Tab };
    expanded = false;
    return load();
  }
  function scopeMenu(line, draft, label, choices) {
    const wrap = div(line, "flow-scope");
    const trigger = el(wrap, "button", null, "flow-scope-trigger");
    trigger.type = "button";
    trigger.setAttribute("aria-haspopup", "menu");
    trigger.setAttribute("aria-expanded", "false");
    trigger.setAttribute("aria-controls", "flow-scope-options");
    const menu = div(wrap, "flow-scope-options");
    menu.id = "flow-scope-options";
    menu.setAttribute("role", "menu");
    menu.setAttribute("aria-label", label);
    menu.hidden = true;
    function closeMenu(focus) {
      menu.hidden = true;
      trigger.setAttribute("aria-expanded", "false");
      if (focus) trigger.focus();
    }
    const options = choices.map(([value, text, count]) => {
      const selected = draft.Tab === value;
      const option = el(menu, "button", text);
      option.type = "button";
      option.tabIndex = -1;
      option.setAttribute("role", "menuitemradio");
      option.setAttribute("aria-checked", selected);
      if (count != null) el(option, "span", count, "flow-scope-count");
      if (selected) {
        trigger.textContent = text;
        if (count != null) el(trigger, "span", count, "flow-scope-count");
        trigger.setAttribute(
          "aria-label",
          label + " · " + text + (count == null ? "" : " · " + count),
        );
      }
      option.onclick = () => {
        closeMenu(true);
        if (selected) return;
        draft.Tab = value;
        filters.requestSubmit();
      };
      return option;
    });
    function show(index) {
      menu.hidden = false;
      trigger.setAttribute("aria-expanded", "true");
      options[index].focus({ preventScroll: true });
    }
    trigger.onclick = () => {
      if (!menu.hidden) return closeMenu(true);
      show(choices.findIndex(([value]) => draft.Tab === value));
    };
    wrap.onkeydown = (event) => {
      const index = options.indexOf(event.target);
      const last = options.length - 1;
      switch (event.key) {
        case "ArrowDown":
          show(index === last ? 0 : index + 1);
          break;
        case "ArrowUp":
          show(index <= 0 ? last : index - 1);
          break;
        case "Home":
          show(0);
          break;
        case "End":
          show(last);
          break;
        case "Escape":
          closeMenu(true);
          break;
        default:
          return;
      }
      event.preventDefault();
    };
    wrap.addEventListener("focusout", (event) => {
      if (!wrap.contains(event.relatedTarget)) closeMenu(false);
    });
    // Safari may move focus to the page on mouse-down before a button click.
    wrap.onmousedown = (event) => event.preventDefault();
  }
  document.addEventListener("click", (event) => {
    const wrap = filters.querySelector(".flow-scope");
    if (
      wrap &&
      !wrap.contains(event.target) &&
      wrap.contains(document.activeElement)
    )
      document.activeElement.blur();
  });
  function renderFilters(mode) {
    const form = filters;
    const draft = { ...q };
    const line = div(form, "pr-flex flow-search");
    const search = field(line, "", draft, "Search", "search");
    search.placeholder = "Номер или название PR";
    search.setAttribute("aria-label", search.placeholder);
    if (!dev && tabKey(mode) === "queue")
      scopeMenu(line, draft, "Готовность", [
        ["queue", "Готовы к ревью"],
        ["draft", "Черновики", board.Counts.draft || 0],
        ...(admin ? [["hidden", "Скрытые", board.Counts.hidden || 0]] : []),
      ]);
    if (!dev && tabKey(mode) === "done")
      scopeMenu(line, draft, "История", [
        ["done", "С ревью"],
        ["archive", "Архив без ревью", board.Counts.archive || 0],
      ]);
    const fields = div(form, "flow-fields");
    const total = Object.keys(q).filter(
      (k) => !["Tab", "Page", "Search"].includes(k) && q[k],
    ).length;
    let toggle = button(line, "Фильтры" + (total ? " · " + total : ""), () => {
      expanded = !expanded;
      fields.hidden = !expanded;
      toggle.setAttribute("aria-expanded", expanded);
    });
    fields.hidden = !expanded;
    toggle.setAttribute("aria-expanded", expanded);
    el(line, "button", "Применить", "btn btn-accent").type = "submit";
    button(line, "Сбросить", resetFilters, "pr-text");
    small(line, board.Total + " PR");
    field(fields, "Репозиторий", draft, "Repo");
    field(fields, "Автор", draft, "Author");
    field(fields, "Язык", draft, "Language");
    field(fields, "Сложность", draft, "Complexity", "", {
      "": "Все",
      XS: "XS",
      S: "S",
      M: "M",
      L: "L",
      XL: "XL",
    });
    if (tabKey(mode) === "queue") {
      field(fields, "Возраст от, дней", draft, "Age", "number").min = "0";
      if (mode === "queue")
        field(fields, "Кандидаты", draft, "Status", "", {
          "": "Все",
          yes: "Есть",
          no: "Нет",
        });
    } else {
      if (!dev) field(fields, "Проверяющий", draft, "Reviewer");
      field(
        fields,
        "Дедлайн · " + board.Policy.Zone,
        draft,
        "Deadline",
        "date",
      );
      field(fields, "Статус", draft, "Status", "", {
        "": "Все",
        ...(mode === "active"
          ? {
              late: "Просрочено",
              soon: "Менее 3 часов",
              extended: "Продлено",
              error: "Ошибка отправки",
            }
          : mode === "done"
            ? {
                approved: results.approved,
                changes: results.changes,
                review: results.review,
              }
            : { cancelled: results.cancelled, dismissed: results.dismissed }),
      });
    }
    form.oninput = () => {
      editing = true;
    };
    form.onsubmit = (e) => {
      e.preventDefault();
      if (draft.Tab !== mode) delete draft.Status;
      q = { ...draft, Page: 0 };
      load();
    };
  }
  function cycle(p, x) {
    el(
      p,
      "strong",
      "@" + x.Login + " · " + (results[x.Result] || "На проверке"),
    );
    if (x.AwaitingDetails && !x.Result) {
      small(p, "Ожидаем историю GitHub для расчёта срока");
      return;
    }
    small(
      p,
      (x.UnknownStart ? "Назначение неизвестно" : date(x.Start)) +
        " → " +
        date(x.Result ? x.Finished : x.Due),
    );
    if (!x.Result) {
      const n = el(p, "span");
      n.dataset.due = x.Due;
      timer(n);
      small(
        p,
        x.Delivery + (x.Extensions?.length ? "" : " · продлений 0"),
      ).className = x.Delivery.includes("Ошибка") ? "pr-tag late" : "";
      if (x.Extensions?.length)
        el(p, "span", "Продлено ×" + x.Extensions.length, "pr-tag");
      if (!x.Verified && Date.parse(x.Due) <= Date.now())
        small(p, "Просрочка требует проверки");
    } else if (["approved", "review", "changes"].includes(x.Result)) {
      if (x.UnknownStart) {
        if (x.URL) anchor(p, "Результат", x.URL);
        return;
      }
      small(
        p,
        (Date.parse(x.Finished) <= Date.parse(x.Due)
          ? "В срок"
          : "Позже срока") +
          " · " +
          duration(Date.parse(x.Finished) - Date.parse(x.Start)) +
          " · продлений " +
          (x.Extensions?.length || 0),
      );
      if (x.URL) anchor(p, "Результат", x.URL);
    }
  }
  function timer(n) {
    const t = Date.parse(n.dataset.due) - Date.now();
    n.className =
      "pr-tag " +
      (t <= 0 ? "late" : t < 10800000 ? "attention" : "flow-on-time");
    n.textContent = (t <= 0 ? "Просрочено на " : "Осталось ") + duration(t);
  }
  setInterval(() => root.querySelectorAll("[data-due]").forEach(timer), 15000);
  async function visibility(row, restore) {
    await mutate({ Action: restore ? "restore" : "hide", IID: row.IID });
    const legacy = document.querySelector("#pr-legacy");
    if (legacy?.open) legacy.open = false;
  }
  function confirmHide(row) {
    const p = open("Скрыть PR #" + row.IID + "?");
    el(p, "strong", row.Title);
    el(
      p,
      "p",
      "PR исчезнет из списка для всей команды и останется скрытым после синхронизации. В репозитории ничего не изменится.",
    );
    if (row.Tab === "active")
      el(
        p,
        "p",
        "TeamPulse приостановит напоминания и перестанет учитывать активное ревью в нагрузке.",
        "flow-warning",
      );
    small(p, "Вернуть PR можно в разделе «Действующие» → «Скрытые».");
    const bar = div(p);
    button(bar, "Отмена", () => modal.close());
    primary(bar, "Скрыть PR", () => visibility(row, false));
  }
  async function detail(row) {
    const b = await api({ View: "list", Tab: row.Tab, IID: row.IID }),
      r = b.Rows?.[0];
    if (!r) {
      await load();
      throw Error("Состояние PR изменилось");
    }
    let p = open("#" + r.IID + " " + r.Title);
    anchor(p, b.Repo || "Открыть PR", r.URL);
    if (r.NeedsSync || r.Confirming) {
      el(
        p,
        "p",
        r.Confirming
          ? "Сверяем состав проверяющих с GitHub. Повторять запрос не нужно."
          : "Пока нет всех данных о файлах или событиях. Рекомендации появятся после синхронизации.",
        "flow-warning",
      );
    }
    if (admin && b.GitHub)
      button(p, "Обновить #" + r.IID, () => sync(r.IID), "pr-text");
    small(
      p,
      "@" +
        r.Author +
        " · " +
        r.Size.Label +
        " · " +
        (r.Size.Modules || []).join(", "),
    );
    for (const team of r.Teams || [])
      small(
        p,
        "Ревью запрошено у команды " +
          team +
          " в GitHub. Персональный дедлайн не установлен.",
      );
    if (r.Tab === "hidden") {
      small(p, "Скрыт " + date(r.HiddenAt));
      primary(p, "Восстановить", () => visibility(r, true));
    }
    for (let x of r.Tab === "hidden" ? [] : r.Cycles || []) {
      let part = box(p);
      cycle(part, x);
      if (!x.UnknownStart && !x.AwaitingDetails)
        small(part, "Дедлайн " + date(x.Due) + " · " + (x.Comment || ""));
      if (x.AwaitingDetails || r.Confirming) continue;
      const cmd = (Action, more = {}) =>
        mutate({ Action, Cycle: x.ID, IID: r.IID, Login: x.Login, ...more });
      if (
        !dev &&
        !x.Verified &&
        !x.UnknownStart &&
        (!x.Result
          ? Date.now() > Date.parse(x.Due)
          : ["approved", "changes", "review"].includes(x.Result) &&
            Date.parse(x.Finished) > Date.parse(x.Due))
      ) {
        button(
          part,
          "Подтвердить просрочку",
          () =>
            confirm(
              "Убедились, что технические ошибки и сбои уведомлений исключены?",
            ) && cmd("verify"),
        );
      }
      if (x.Result) continue;
      if (
        b.Self === x.Login &&
        x.CanExtend &&
        Date.parse(x.Due) > Date.now() &&
        (x.Extensions?.length || 0) < x.Terms.PerPR
      )
        button(part, "Продлить на " + x.Terms.Extra + " ч", () =>
          cmd("extend", { Expected: x.Due }),
        );
      if (dev) continue;
      let bar = div(part);
      if (!r.NeedsSync && r.Tab !== "draft") {
        reviewerPicker(bar, r, x);
        overridePicker(part, r, b, x);
      }
      if (b.Policy.Telegram && !r.NeedsSync)
        button(bar, "Напомнить", () => cmd("remind"));
      button(
        bar,
        "Отменить назначение",
        () => confirm("Снять назначение @" + x.Login + "?") && cmd("cancel"),
      );
      if (admin) {
        let edit = {},
          line = div(part);
        field(line, "Новый срок", edit, "Due", "datetime-local");
        button(line, "Изменить", () => {
          if (!edit.Due || Date.parse(edit.Due) <= Date.now())
            throw Error("Выберите дату и время в будущем");
          if (confirm("Изменить дедлайн без списания продления?"))
            return cmd("deadline", { Due: new Date(edit.Due).toISOString() });
        });
      }
    }
    if (r.Tab === "queue") {
      overridePicker(p, r, b);
      const excluded = (r.Choices || []).filter((c) => c.Reason);
      if (excluded.length) {
        const info = el(p, "details");
        el(info, "summary", "Почему недоступны некоторые разработчики");
        for (const c of excluded) small(info, "@" + c.Login + " · " + c.Reason);
      }
    }
    if (!dev) {
      el(p, "h3", "История");
      for (let h of r.History || [])
        small(
          p,
          date(h.At) + " · " + h.Actor + " · " + (results[h.Text] || h.Text),
        );
    }
  }
  let picker;
  function closePicker() {
    if (!picker) return;
    picker.trigger.setAttribute("aria-expanded", "false");
    picker.trigger.removeAttribute("aria-controls");
    picker.menu.remove();
    picker = null;
  }
  document.addEventListener("click", (event) => {
    if (picker && !event.composedPath().includes(picker.wrap)) closePicker();
  });
  document.addEventListener("focusin", (event) => {
    if (picker && !picker.wrap.contains(event.target)) closePicker();
  });
  document.addEventListener("keydown", (event) => {
    if (picker && event.key === "Escape") {
      event.preventDefault();
      const { trigger } = picker;
      closePicker();
      trigger.focus();
    }
  });
  modal.addEventListener("close", () => {
    if (picker && modal.contains(picker.wrap)) closePicker();
  });
  function overridePicker(parent, row, b, old) {
    if (
      !admin ||
      row.NeedsSync ||
      row.Confirming ||
      !row.Choices?.some((c) => c.Full)
    )
      return;
    const section = el(parent, "details");
    el(section, "summary", "Превышение лимита");
    section.open = !b.Policy.HideFull;
    reviewerPicker(section, row, old, true);
  }
  function reviewerPicker(bar, row, old, override = false) {
    const wrap = div(bar, "flow-picker");
    // Keep the trigger usable while fetching so a second click can dismiss it.
    const trigger = el(
      wrap,
      "button",
      override
        ? "Выбрать сверх лимита"
        : old
          ? "Переназначить"
          : "Назначить проверяющего",
      "btn btn-outline",
    );
    trigger.type = "button";
    trigger.setAttribute("aria-expanded", "false");
    trigger.onclick = async () => {
      if (picker?.wrap === wrap) return closePicker();
      closePicker();
      const menu = div(wrap, "flow-menu");
      menu.id = "flow-reviewers";
      trigger.setAttribute("aria-controls", menu.id);
      trigger.setAttribute("aria-expanded", "true");
      picker = { wrap, trigger, menu };
      small(menu, "Загружаю список…");
      try {
        const b = await api({ View: "list", Tab: row.Tab, IID: row.IID });
        if (picker?.menu !== menu) return;
        const r = b.Rows?.[0];
        menu.replaceChildren();
        if (
          !r ||
          r.Tab !== row.Tab ||
          r.NeedsSync ||
          r.Confirming ||
          (old && !r.Cycles?.some((x) => x.ID === old.ID && !x.Result))
        ) {
          small(menu, "Состояние PR изменилось. Обновите список.");
          button(menu, "Обновить список", load, "pr-text");
          return;
        }
        choose(menu, r, b, old, override);
      } catch (e) {
        menu.replaceChildren();
        small(menu, e.message);
      }
      menu.scrollIntoView?.({ block: "nearest" });
    };
  }
  function choose(p, r, b, old, override) {
    const cfg = b.Policy,
      form = { Hours: cfg.Hours, Comment: "", Search: "" };
    let showAll = false;
    const switcher = div(p, "flow-choice-tabs");
    switcher.hidden = override;
    switcher.setAttribute("role", "group");
    switcher.setAttribute("aria-label", "Подбор проверяющего");
    const recommended = el(switcher, "button", "Рекомендуемые");
    const everyone = el(switcher, "button", "Все подходящие");
    for (const tab of [recommended, everyone]) {
      tab.type = "button";
      tab.onclick = () => {
        showAll = tab === everyone;
        draw();
      };
    }
    const search = field(p, "", form, "Search", "search");
    search.placeholder = "Имя или GitHub";
    search.setAttribute("aria-label", "Имя или GitHub");
    const items = div(p, "flow-options");
    const options = el(p, "details");
    const planned = el(
      options,
      "summary",
      "Срок и комментарий · " + cfg.Hours + " ч",
    );
    const inputs = div(options, "flow-choice-inputs");
    let hours = field(
      inputs,
      cfg.Work ? "Срок, рабочих ч" : "Срок, ч",
      form,
      "Hours",
      "number",
    );
    hours.min = "1";
    hours.max = "720";
    hours.step = "1";
    hours.required = true;
    const deadline = small(
      options,
      "Ожидаемый дедлайн · " + date(b.PlannedDue),
    );
    let request = 0;
    hours.onchange = async () => {
      try {
        const id = ++request;
        items.replaceChildren();
        deadline.textContent = "";
        if (!hours.reportValidity()) return;
        small(items, "Пересчитываю доступность…");
        const fresh = await api({
          View: "list",
          Tab: r.Tab,
          IID: r.IID,
          Hours: form.Hours,
        });
        if (id !== request) return;
        if (
          !fresh.Rows?.length ||
          fresh.Rows[0].Tab !== r.Tab ||
          fresh.Rows[0].NeedsSync ||
          fresh.Rows[0].Confirming
        )
          throw Error("Состояние PR изменилось. Откройте его ещё раз.");
        b = fresh;
        planned.textContent = "Срок и комментарий · " + form.Hours + " ч";
        deadline.textContent = "Ожидаемый дедлайн · " + date(b.PlannedDue);
        r = fresh.Rows[0];
        draw();
      } catch (e) {
        toast(e.message, true);
      }
    };
    field(inputs, "Комментарий проверяющему", form, "Comment").maxLength = 1000;
    function draw() {
      items.replaceChildren();
      const available = (r.Choices || []).filter((c) =>
        override ? b.Role === "admin" && c.Full : !c.Reason,
      );
      const match = (c) =>
        (c.Login + " " + b.People[c.Login].Name)
          .toLowerCase()
          .includes(form.Search.trim().replace(/^@/, "").toLowerCase());
      recommended.setAttribute("aria-pressed", !showAll);
      everyone.setAttribute("aria-pressed", showAll);
      const matched = available.filter(match);
      const candidates =
        showAll || override ? matched : matched.slice(0, cfg.Top);
      search.parentElement.hidden = available.length <= 5 && !form.Search;
      if (!candidates.length) {
        const reasons = [
          ...new Set(
            (r.Choices || [])
              .map((c) => c.Reason)
              .filter((t) => t && t !== "Автор PR"),
          ),
        ];
        small(
          items,
          available.length
            ? "Никого не нашли"
            : override
              ? "Нет кандидатов сверх лимита"
              : "Нет доступных проверяющих" +
                (reasons.length ? " · " + reasons.join(" · ") : ""),
        );
      }
      for (const c of candidates) addCandidate(items, c);
      if (candidates.some((c) => c.PreviewOnly))
        small(
          items,
          b.Publish
            ? "Подбор по опыту и нагрузке. Для назначения обновите список участников GitHub."
            : "Подбор по опыту и нагрузке. Для назначения подключите токен GitHub и обновите PR.",
        ).className = "flow-preview";
    }
    function addCandidate(container, c) {
      const w = b.People[c.Login],
        option = el(container, "details", null, "flow-choice");
      option.name = "reviewer";
      const header = el(option, "summary", null, "flow-person");
      avatar(header, c.Login, w.Name);
      const name = el(
        header,
        "span",
        w.Name && w.Name !== c.Login ? w.Name : "@" + c.Login,
      );
      small(
        name,
        (w.Name && w.Name !== c.Login ? "@" + c.Login + " · " : "") +
          "свободно " +
          Math.max(0, w.Count - w.Active) +
          " из " +
          w.Count +
          " · нагрузка " +
          w.Load +
          "/" +
          w.Limit,
      );
      const score = el(header, "b", Math.round(c.Score) + "/100");
      score.title = "Рейтинг рекомендации";
      if (c.Previous) small(name, "Предыдущий проверяющий");
      const part = div(option, "flow-reasons");
      const explanation = el(part, "details");
      el(explanation, "summary", "Почему рекомендован");

      if (c.Previous) small(explanation, "Предыдущий ревьюер");
      small(
        explanation,
        "Рейтинг " +
          c.Score.toFixed(1) +
          "/100 · компетенции " +
          c.Skill.toFixed(1) +
          "%",
      ).title =
        "Файлы, стек, репозиторий, ревью, ёмкость, баланс · " +
        c.Parts.map((v) => Math.round(v * 100) + "%").join(" / ");
      small(
        explanation,
        "Знакомых файлов " +
          c.Files +
          " из " +
          r.Size.Files +
          " · знакомых каталогов " +
          c.Modules +
          " · аналогичных ревью " +
          c.Reviews,
      );
      small(
        explanation,
        "Активных " +
          w.Active +
          "/" +
          w.Count +
          " · нагрузка " +
          w.Load +
          "/" +
          w.Limit +
          " → " +
          c.After +
          " · 7/30 дней " +
          w.Week +
          "/" +
          w.Month +
          " · просрочено " +
          w.Late,
      );
      small(explanation, "Telegram · " + w.Connection);
      if (c.Parts[1] > 0 || c.Parts[4] > 0.5) {
        const reasons = [];
        if (c.Parts[1] > 0)
          reasons.push(
            "Опыт работы с " + Math.round(c.Parts[1] * 100) + "% языков PR",
          );
        if (c.Parts[4] > 0.5)
          reasons.push("После назначения свободно больше половины ёмкости");
        small(explanation, reasons.join(" · "));
      }
      small(
        part,
        "После назначения " +
          c.After +
          " из " +
          w.Limit +
          " ед. · " +
          date(b.PlannedDue),
      );
      if (c.Reason) el(part, "p", c.Reason, "pr-tag late");
      if (c.PreviewOnly) return;
      if (c.Full)
        field(part, "Причина превышения лимита", {}, "Reason").required = true;
      primary(
        part,
        "Назначить @" +
          c.Login +
          " на #" +
          r.IID +
          (b.GitHub ? " в GitHub" : " локально"),
        async () => {
          if (!hours.reportValidity()) return;
          const reason = part.querySelector("input");
          if (reason && !reason.value.trim()) {
            reason.focus();
            throw Error("Укажите причину превышения лимита");
          }
          const Reason = reason?.value || "";
          await mutate({
            Action: "assign",
            IID: r.IID,
            Cycle: old?.ID,
            Login: c.Login,
            Hours: form.Hours,
            Comment: form.Comment,
            Reason,
          });
        },
      );
    }
    search.addEventListener("input", draw);
    draw();
  }
  const columns = {
    Name: "name",
    Login: "github_username",
    Telegram: "telegram_username",
    Team: "team",
    Status: "status",
    MaxReviews: "max_reviews",
    MaxLoad: "max_load",
  };
  function download(template) {
    const safe = (v) =>
      '"' +
      String(v ?? "")
        .replace(/^([\s]*[=+\-@])/, "'$1")
        .replaceAll('"', '""') +
      '"';
    let lines = [Object.values(columns).join(",")];
    if (!template)
      for (let w of Object.values(board.People))
        lines.push(
          Object.keys(columns)
            .map((k) => safe(w[k]))
            .join(","),
        );
    let a = el(panel, "a");
    a.href = URL.createObjectURL(
      new Blob(["\ufeff" + lines.join("\r\n")], {
        type: "text/csv;charset=utf-8",
      }),
    );
    a.download = template ? "template.csv" : "developers.csv";
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 2000);
    a.remove();
  }
  function upload() {
    let p = open("Импорт CSV"),
      file = el(p, "input"),
      form = { Update: false };
    file.type = "file";
    file.accept = ".csv";
    file.className = "flow-drop";
    small(
      p,
      "Выберите или перетащите CSV в поле выше. UTF-8 · запятая или точка с запятой.",
    );
    const mode = field(
      p,
      "Обновлять существующие профили",
      form,
      "Update",
      "checkbox",
    );
    let out = div(p, "flow-list");
    file.onchange = mode.onchange = () => out.replaceChildren();
    function preview(data) {
      out.replaceChildren();
      el(out, "h3", data.Message);
      modal.classList.add("flow-wide");
      let table = statsTable(out, [
        "Строка",
        "Имя",
        "GitHub",
        "Telegram",
        "Команда",
        "Статус",
        "Лимит PR",
        "Лимит ед.",
        "Результат",
      ]);
      for (let item of data.Preview || []) {
        let row = el(table, "tr");
        for (let v of [
          item.Line,
          item.Data.Name,
          item.Data.Login,
          item.Data.Telegram,
          item.Data.Team,
          statuses[item.Data.Status] || item.Data.Status,
          item.Data.MaxReviews || "По проекту",
          item.Data.MaxLoad || "По проекту",
          item.Error || item.Action,
        ])
          el(row, "td", v, item.Error ? "flow-minus" : "");
      }
    }
    button(p, "Предпросмотр", async () => {
      if (!file.files.length) throw Error("Выберите файл");
      const source = file.files[0],
        Update = form.Update;
      if (source.size > 1048576)
        throw Error("Разделите CSV на файлы меньше 1 МиБ");
      const CSV = new TextDecoder("utf-8", { fatal: true }).decode(
        await source.arrayBuffer(),
      );
      const data = await api({ Action: "preview", CSV, Update });
      if (source !== file.files[0] || Update !== form.Update) return;
      preview(data);
      if (!data.Preview.some((r) => !r.Error && r.Action !== "Пропустить"))
        return;
      primary(out, "Подтвердить импорт", async () => {
        if (confirm("Импортировать корректные строки?"))
          preview(await mutate({ Action: "import", CSV, Update }, true));
      });
    });
  }
  function profile(w, status) {
    let p = open(w ? "@" + w.Login : "Добавить разработчика"),
      d = { Status: "active", Role: "developer" };
    if (w)
      for (let k of [
        ...Object.keys(columns),
        "User",
        "Role",
        "From",
        "Until",
        "Note",
        "Disabled",
      ])
        d[k] = w[k];
    if (status) d.Status = status;
    const actions = p;
    if (admin) {
      const name = field(p, "Имя и фамилия", d, "Name");
      const login = field(p, "GitHub username", d, "Login");
      login.disabled = !!w;
      if (!w) {
        name.required = login.required = true;
        name.focus();
        login.placeholder = "Логин без @";
      }
      field(
        p,
        w ? "Telegram username" : "Telegram (необязательно)",
        d,
        "Telegram",
      );
      field(p, w ? "Команда" : "Команда (необязательно)", d, "Team");
      if (!w) {
        p = el(p, "details");
        el(p, "summary", "Доступ, лимиты и статус");
      }
      field(p, "Логин TeamPulse", d, "User");
      field(p, "Права в проекте", d, "Role", "", {
        "": "Разработчик",
        developer: "Разработчик",
        manager: "Менеджер команды",
      });
      small(
        p,
        "Проверьте логин перед выдачей доступа. Ссылка на раздел для участников",
      );
      anchor(
        p,
        location.origin + url.replace("/api", ""),
        location.origin + url.replace("/api", ""),
      );
      field(p, "Лимит PR", d, "MaxReviews", "number");
      field(p, "Лимит единиц", d, "MaxLoad", "number");
      small(p, "0 — использовать лимит проекта");
      field(p, "Исключить из распределения", d, "Disabled", "checkbox");
    }
    if (!dev) {
      const statusField = field(p, "Статус", d, "Status", "", statuses);
      if (!admin) statusField.querySelector('[value="fired"]').disabled = true;
      const from = field(p, "Начало отсутствия", d, "From", "date");
      const until = field(p, "Последний день", d, "Until", "date");
      function dates() {
        const show = ["vacation", "sick", "trip", "away"].includes(d.Status);
        from.parentNode.hidden = until.parentNode.hidden = !show;
        if (!show) d.From = d.Until = from.value = until.value = "";
      }
      statusField.onchange = dates;
      dates();
      field(p, "Комментарий", d, "Note");
      if (w?.Active) {
        const warning = el(
          p,
          "p",
          "У разработчика имеется " +
            w.Active +
            " активных ревью. Выберите дальнейшее действие.",
        );
        button(p, "Переназначить ревью вручную", () => {
          modal.close();
          q = { Tab: "active", Reviewer: "@" + w.Login };
          return load();
        });
        const active = div(p, "flow-list");
        button(p, "Вернуть PR в очередь", async () => {
          const page = await api({
            View: "list",
            Tab: "active",
            Reviewer: "@" + w.Login,
          });
          active.replaceChildren();
          for (const row of page.Rows || []) {
            const x = row.Cycles.find((v) => v.Login === w.Login && !v.Result);
            if (!x) continue;
            const item = box(active);
            el(item, "strong", "#" + row.IID + " " + row.Title);
            if (row.Confirming || x.AwaitingDetails) {
              small(item, "Дождитесь синхронизации");
              continue;
            }
            if (row.Cycles.length > 1)
              small(item, "Другие назначения останутся активными");
            button(item, "Снять назначение @" + w.Login, async () => {
              if (
                !confirm(
                  "Отменить ревью @" + w.Login + " для #" + row.IID + "?",
                )
              )
                return;
              await mutate(
                { Action: "cancel", IID: row.IID, Cycle: x.ID, Login: w.Login },
                true,
              );
              item.remove();
              w.Active = board.People[w.Login].Active;
              warning.textContent = w.Active
                ? "Осталось активных ревью · " + w.Active
                : "Все назначения сняты. Можно сохранить статус.";
            });
          }
        });
      }
      primary(actions, "Сохранить", async () => {
        if (!w) {
          for (const input of actions.querySelectorAll("input[required]"))
            if (!input.reportValidity()) return;
          d.Login = d.Login.trim().replace(/^@/, "").toLowerCase();
        }
        let Keep = false;
        if (
          w?.Active &&
          (d.Status !== w.Status ||
            d.Disabled !== w.Disabled ||
            d.From !== w.From ||
            d.Until !== w.Until)
        ) {
          if (d.Status === "fired")
            throw Error("Сначала снимите все назначения");
          if (!(Keep = confirm("Оставить текущие назначения?"))) return;
        }
        if (
          d.Status === "fired" &&
          w?.Status !== "fired" &&
          !confirm(
            "Закрыть доступ @" +
              d.Login +
              " и отключить Telegram? История останется в проекте.",
          )
        )
          return;
        if (
          admin &&
          d.Status !== "fired" &&
          d.User &&
          (d.User !== w?.User ||
            d.Role !== w?.Role ||
            (d.Role === "manager" && d.Team !== w?.Team)) &&
          !confirm(
            "Предоставить " +
              d.User +
              " доступ к Code Review как " +
              (d.Role === "manager"
                ? "менеджеру команды " + d.Team
                : "разработчику @" + d.Login) +
              "?",
          )
        )
          return;
        await mutate({ Action: "member", Member: d, Create: !w, Keep }, !w);
        if (!w && modal.open) await people(d.Login);
      });
    }
    if (w && !w.Saved && admin)
      small(p, "Сохраните профиль, чтобы создать ссылку Telegram.");
    if (w?.Saved && (admin || w.Login === board.Self)) {
      small(p, "Telegram · " + (board.Bot ? w.Connection : "бот не настроен"));
      const link = div(p, "flow-info");
      if (board.Bot && w.Status !== "fired")
        button(p, "Создать ссылку Telegram", async () => {
          let res = await api({ Action: "link", Login: w.Login });
          link.replaceChildren();
          await load();
          small(
            link,
            "Одноразовая ссылка на 15 минут. Передайте её только владельцу профиля.",
          );
          anchor(link, res.Link, res.Link);
        });
    }
  }
  function progress(parent, value, max, label, cls = "") {
    const p = el(parent, "progress", null, cls);
    p.max = Math.max(0.01, max);
    p.value = value;
    p.setAttribute("aria-label", label);
    p.title = label;
  }
  function statsTable(out, headings) {
    const wrap = div(out, "table-wrap"),
      table = el(wrap, "table", null, "t t-sm"),
      row = el(el(table, "thead"), "tr");
    for (const h of headings) el(row, "th", h).scope = "col";
    return el(table, "tbody");
  }
  function todayInZone(zone) {
    const parts = new Intl.DateTimeFormat("en", {
      timeZone: zone,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
    }).formatToParts();
    return ["year", "month", "day"]
      .map((key) => parts.find((p) => p.type === key).value)
      .join("-");
  }
  async function people(added = "") {
    const report = await api({ View: "analytics" });
    board.People = report.People;
    const p = open(dev ? "Моя статистика" : "Разработчики"),
      data = Object.values(report.People),
      today = todayInZone(report.Policy.Zone);
    modal.classList.toggle("flow-wide", !dev);
    if (admin) {
      const bar = div(p);
      button(bar, "Импортировать CSV", upload);
      button(bar, "Экспортировать CSV", () => download(false));
      button(bar, "Скачать шаблон", () => download(true));
    }
    if (dev && report.Self) {
      const me = report.People[report.Self];
      const meBox = box(p);
      el(meBox, "strong", me.Name + " · @" + me.Login);
      small(
        meBox,
        "Telegram · " + me.Connection + " · продлений осталось " + me.Remaining,
      );
      button(meBox, "Мой профиль и Telegram", () => profile(me));
    }
    const opts = { period: "30", sort: "Load", filter: "", search: "" };
    const form = div(p, "pr-flex flow-team-filters"),
      sum = div(p, "flow-metrics"),
      insight = div(p, "flow-insight"),
      out = div(p, "flow-report");
    field(form, "Период", opts, "period", "", {
      1: "Сегодня",
      7: "7 дней",
      30: "30 дней",
      custom: "Свой период",
    });
    const from = field(form, "С", opts, "from", "date"),
      to = field(form, "По", opts, "to", "date");
    if (!dev) {
      field(form, "Поиск", opts, "search", "search").placeholder =
        "Имя, логин, команда";
      field(form, "Статус", opts, "filter", "", { "": "Все", ...statuses });
      field(form, "Порядок", opts, "sort", "", {
        Load: "По нагрузке",
        Name: "По имени",
        Month: "По числу ревью",
        Late: "По просрочкам",
        Units: "По работе за период",
      });
    }
    const total = (arr, k) => arr.reduce((s, v) => s + Number(v[k]), 0);
    function metric(label, value, tip) {
      const c = div(sum, "flow-metric");
      small(c, label);
      el(c, "strong", value);
      if (tip) c.title = tip;
    }
    function draw() {
      out.replaceChildren();
      sum.replaceChildren();
      insight.replaceChildren();
      from.parentNode.hidden = to.parentNode.hidden = opts.period !== "custom";
      let start = new Date();
      start.setHours(0, 0, 0, 0);
      let end = new Date();
      if (opts.period === "custom") {
        start = new Date((opts.from || "1970-01-01") + "T00:00");
        if (opts.to) end = new Date(opts.to + "T23:59:59.999");
        if (start > end) {
          el(out, "p", "Начало периода позже его окончания", "flow-warning");
          return;
        }
      } else start.setDate(start.getDate() - Number(opts.period) + 1);
      const within = (t) => Date.parse(t) >= start && Date.parse(t) <= end;
      const done = (report.Stats || []).filter((x) => within(x.At));
      const measured = done.filter((x) => !x.UnknownStart),
        n = measured.length,
        times = measured.map((x) => x.Hours).sort((a, b) => a - b),
        eligible = data.filter(
          (w) => w.Available && w.Active < w.Count && w.Load < w.Limit,
        ),
        temp = data.filter(
          (w) =>
            ["vacation", "sick", "trip", "away"].includes(w.Status) &&
            (!w.From || w.From <= today) &&
            (!w.Until || today <= w.Until),
        );
      if (!dev) {
        metric("Разработчики", data.length);
        metric(
          "Доступны",
          eligible.length,
          "Активны, есть доступ и свободная ёмкость",
        );
        metric("Временно недоступны", temp.length);
        metric("PR в очереди", report.Counts.queue || 0);
      }
      metric("Активные ревью", total(data, "Active"));
      metric(
        "Просрочены",
        total(data, "Late"),
        "Включая случаи, ожидающие проверки менеджером",
      );
      metric("Выполнено", done.length);
      metric(
        "Среднее время",
        n ? (total(measured, "Hours") / n).toFixed(1) + " ч" : "—",
      );
      metric(
        "Медиана",
        n
          ? (
              (times[Math.floor(n / 2)] + times[Math.floor((n - 1) / 2)]) /
              2
            ).toFixed(1) + " ч"
          : "—",
      );
      metric(
        "В срок",
        n ? Math.round((total(measured, "OnTime") * 100) / n) + "%" : "—",
      );
      metric("Продления", (report.ExtensionDates || []).filter(within).length);
      if (!done.length)
        small(insight, "За выбранный период нет завершённых ревью.");
      else if (n !== done.length)
        small(
          insight,
          "Срок известен для " +
            n +
            " из " +
            done.length +
            " завершённых проверок. Только они участвуют в расчёте времени.",
        );
      const scarce = Object.entries(report.Scarce || {}).sort(
        (a, b) => b[1] - a[1],
      );
      if (scarce.length) {
        const group = el(insight, "details");
        el(
          group,
          "summary",
          "Меньше двух доступных кандидатов · " + scarce.length + " модулей",
        );
        small(
          group,
          scarce
            .map(
              ([dir, n]) => (dir === "." ? "Корень" : dir) + " (" + n + " PR)",
            )
            .join(", "),
        );
      }
      const byLogin = new Map(
        data.map((w) => [w.Login, { ...w, Units: 0, Done: 0, Overdue: 0 }]),
      );
      for (const x of done) {
        const w = byLogin.get(x.Login);
        if (!w) continue;
        w.Units += x.Units;
        w.Done++;
        if (!x.UnknownStart && !x.OnTime) w.Overdue++;
      }
      const all = [...byLogin.values()];
      const scale = Math.max(1, ...all.map((w) => w.Units));
      const shown = all
        .filter(
          (w) =>
            (!opts.filter || w.Status === opts.filter) &&
            (w.Login + " " + w.Name + " " + w.Team)
              .toLowerCase()
              .includes(opts.search.toLowerCase()),
        )
        .sort(
          (a, b) =>
            (opts.sort === "Name"
              ? a.Name.localeCompare(b.Name, "ru")
              : b[opts.sort] - a[opts.sort]) || a.Login.localeCompare(b.Login),
        );
      if (!dev) {
        const heading = div(out, "pr-flex flow-team-heading");
        el(heading, "h3", "Нагрузка и распределение ревью");
        if (admin) primary(heading, "Добавить", () => profile());
      }
      if (!shown.length) {
        el(
          out,
          "p",
          data.length
            ? "По этим фильтрам никого нет"
            : "Пока нет разработчиков. Добавьте участника или импортируйте CSV.",
          "flow-empty",
        );
        return;
      }
      if (dev) {
        const w = shown[0];
        small(
          out,
          "За 7 дней " +
            w.Week +
            " · за 30 дней " +
            w.Month +
            " · нагрузка " +
            w.Load +
            " из " +
            w.Limit,
        );
        progress(out, w.Load, w.Limit, "Текущая нагрузка");
        small(
          out,
          "За выбранный период выполнено " +
            w.Done +
            " ревью на " +
            w.Units +
            " ед.",
        );
        return;
      }
      small(
        out,
        "Цвет показывает текущую нагрузку. Синие полосы сравнивают объём завершённых ревью за выбранный период в единицах сложности.",
      );
      const tbody = statsTable(out, [
        "Разработчик",
        "Доступность",
        "Активные PR",
        "Нагрузка",
        "7 дней",
        "30 дней",
        "Просрочено",
        "За период",
      ]);
      for (const w of shown) {
        const row = el(tbody, "tr"),
          who = el(row, "td");
        const person = div(who, "flow-person");
        avatar(person, w.Login, w.Name);
        button(person, w.Name, () => profile(w), "pr-text");
        if (w.Login === added) row.classList.add("flow-added");
        small(who, "@" + w.Login + (w.Team ? " · " + w.Team : ""));
        small(
          who,
          (w.Skills || []).slice(0, 3).join(", ") || "Нет данных о навыках",
        ).title = (w.Skills || []).join(", ");
        small(who, (w.Telegram || "Telegram") + " · " + w.Connection);
        const avail = el(row, "td");
        const status = field(
          avail,
          "",
          { Status: w.Status },
          "Status",
          "",
          statuses,
        );
        status.setAttribute("aria-label", "Статус @" + w.Login);
        status.disabled = w.Status === "fired" && !admin;
        if (!admin) status.querySelector('[value="fired"]').disabled = true;
        status.onchange = () => profile(w, status.value);
        if (w.From || w.Until)
          small(
            avail,
            (w.From > today ? "По плану с " : "С ") +
              (w.From || "сегодня") +
              (w.Until ? " по " + w.Until : ""),
          );
        if (w.Disabled) small(avail, "Исключён из распределения");
        if (w.AccessMissing) small(avail, "Нет подтверждения доступа GitHub");
        small(avail, "Доступность " + w.Days + "/30 дн.");
        small(avail, "Продлений осталось " + w.Remaining);
        const active = el(row, "td", w.Active + " / " + w.Count);
        if (w.Active >= w.Count) active.className = "flow-minus";
        const load = el(row, "td", w.Load + " / " + w.Limit, "flow-load"),
          ratio = w.Load / w.Limit;
        progress(
          load,
          w.Load,
          w.Limit,
          "Загрузка " + Math.round(ratio * 100) + "%",
          ratio < 0.6 ? "green" : ratio <= 0.85 ? "yellow" : "red",
        );
        if (w.Load > w.Limit || w.Active > w.Count)
          small(load, "Лимит превышен");
        else if (w.Available && w.Active === 0 && w.Month === 0 && w.Days >= 7)
          small(load, "Нет задач за 30 дн.");
        el(row, "td", w.Week);
        el(row, "td", w.Month);
        const late = el(row, "td", w.Late, w.Late ? "flow-minus" : "");
        if (w.Violations)
          small(late, "Учтено " + w.Violations).title =
            "Подтверждённые активные и за последние 30 дней";
        if (w.Overdue > 1)
          small(late, "Позже срока " + w.Overdue + " за период").className =
            "late";
        const dist = el(row, "td", w.Units.toFixed(1) + " ед.", "flow-load");
        progress(dist, w.Units, scale, "Выполнено " + w.Units + " ед.");
        small(dist, w.Done + " ревью");
      }
    }
    form.addEventListener("input", draw);
    draw();
    const newRow = out.querySelector(".flow-added");
    if (newRow) {
      newRow.querySelector("button").focus({ preventScroll: true });
      newRow.scrollIntoView?.({ block: "center" });
    }
    added = "";
  }
  async function settings() {
    const data = await api({ View: "settings" });
    let p = open("Настройки Code Review"),
      cfg = data.Policy;
    small(
      p,
      "GitHub · " +
        (board.GitHub && board.Publish ? "токен сохранён" : "нет подключения") +
        " · Telegram · " +
        (board.Bot ? "настроен" : "нет подключения") +
        " · синхронизация " +
        date(board.Updated),
    );
    if (admin) {
      const botSettings = el(
        p,
        "a",
        board.Bot ? "Настройки Telegram-бота" : "Подключить Telegram-бота",
      );
      botSettings.href = url
        .replace("/api", "")
        .replace(/\/reviews$/, "/settings#telegram");
    }
    if (data.GitHub) {
      small(
        p,
        "GitHub Webhook · " +
          (data.Webhook ? "секрет задан" : "секрет не задан"),
      );
      const hook = el(
        p,
        "code",
        location.origin +
          url
            .replace("/api/projects/", "/hooks/github/")
            .replace(/\/reviews$/, ""),
      );
      hook.title = "Адрес для настройки в GitHub. Требуется публичный HTTPS.";
    }
    button(p, "Проверить подключения", async () =>
      toast((await api({ Action: "check" })).Message),
    );
    function section(title, fields) {
      let group = el(p, "details");
      el(group, "summary", title);
      for (let [k, t] of Object.entries(fields))
        field(
          group,
          t,
          cfg,
          k,
          { number: "number", boolean: "checkbox" }[typeof cfg[k]] || "text",
        );
      return group;
    }
    section("Сроки новых назначений", {
      Hours: "Базовый срок, ч",
      Monthly: "Продлений в месяц",
      Extra: "Продление, ч",
      PerPR: "Продлений на проверку",
      Reminder: "Напомнить за, ч",
      Zone: "Часовой пояс IANA",
      Work: "Рабочее время",
      Weekdays: "Рабочие дни, 1 — Пн, 7 — Вс",
      Start: "Начало, ч",
      End: "Окончание, ч",
      Holidays: "Праздники через запятую, ГГГГ-ММ-ДД",
    });
    const dist = section("Распределение", {
      Top: "Число кандидатов",
      Count: "Лимит PR",
      Load: "Лимит нагрузки",
      Minimum: "Минимум компетенций, %",
      Gap: "Разница для балансировки, п. п.",
      Penalize: "Понижать за просрочки",
      ExcludeLate: "Исключать при просрочках",
      HideFull: "Скрывать перегруженных",
      Comments: "Засчитывать комментарий-ревью",
    });
    for (let [key, labels] of Object.entries({
      Weights: ["Файлы", "Стек", "Репозиторий", "Ревью", "Ёмкость", "Баланс"],
      Factors: ["За файл", "За дополнительный каталог", "За SQL или миграцию"],
      Sizes: ["XS", "S", "M", "L"],
      Units: ["XS", "S", "M", "L", "XL"],
    })) {
      el(
        dist,
        "h3",
        {
          Weights: "Веса",
          Factors: "Баллы сверх числа изменённых строк",
          Sizes: "Верхние пороги сложности",
          Units: "Единицы нагрузки",
        }[key],
      );
      labels.forEach((t, i) => field(dist, t, cfg[key], i, "number"));
    }
    const noticeGroup = section("Уведомления", {
      Telegram: "Включить Telegram",
      NotifyAssign: "Назначение",
      NotifySoon: "Приближение срока",
      NotifyLate: "Просрочка",
      NotifyChange: "Переназначение",
      NotifyManager: "Сообщать менеджерам",
      Managers: "GitHub-логины получателей через запятую",
    });
    small(
      noticeGroup,
      "При пустом списке уведомления о проблемах получают менеджеры команды проверяющего.",
    );
    let bar = div(p);
    primary(bar, "Сохранить", () => mutate({ Action: "policy", Policy: cfg }));
    button(
      bar,
      "Восстановить по умолчанию",
      () =>
        confirm("Сбросить настройки проекта?") && mutate({ Action: "reset" }),
    );
    let log = el(p, "details");
    el(log, "summary", "Журнал изменений");
    for (let e of (data.Events || []).slice().reverse())
      small(log, date(e.At) + " · " + e.Actor + " · " + e.Text);
  }
  load();
  let lastRefresh = Date.now();
  setInterval(() => {
    if (
      (board?.AutoAssign || Date.now() - lastRefresh >= 60000) &&
      !document.hidden &&
      !modal.open &&
      !picker &&
      !root.closest("[hidden]") &&
      !editing &&
      !list.hasAttribute("aria-busy") &&
      !head.querySelector(".flow-auto:disabled") &&
      !filters.contains(document.activeElement)
    ) {
      lastRefresh = Date.now();
      load();
    }
  }, 15000);
})();
