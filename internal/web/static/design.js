(() => {
  const root = document.documentElement;
  function setReportTheme(theme) {
    // Reports disallow scripts, so they cannot read the app's localStorage.
    const explicit = theme === "dark" || theme === "light";
    document.cookie = "tp-report-theme=" + (explicit ? theme : "") + "; Path=/reports/; SameSite=Lax; Max-Age=" + (explicit ? 31536000 : 0) + (location.protocol === "https:" ? "; Secure" : "");
  }
  try {
    const savedTheme = localStorage.getItem("tp-theme");
    root.dataset.theme = savedTheme === "dark" ? "dark" : "light";
    try { setReportTheme(savedTheme); } catch {}
  } catch { root.dataset.theme = "light"; }

  document.addEventListener("DOMContentLoaded", () => {
    document.querySelector(".theme")?.addEventListener("click", () => {
      root.dataset.theme = root.dataset.theme === "dark" ? "light" : "dark";
      try { localStorage.setItem("tp-theme", root.dataset.theme); } catch {}
      try { setReportTheme(root.dataset.theme); } catch {}
      const css = getComputedStyle(root);
      const token = name => css.getPropertyValue("--" + name).trim();
      for (const chart of Object.values(window.Chart?.instances || {})) {
        for (const scale of Object.values(chart.options.scales)) {
          scale.ticks.color = token("muted");
          scale.grid.color = token("grid");
          scale.border.color = token("axis");
        }
        Object.assign(chart.options.plugins.tooltip, {
          backgroundColor: token("bg"), titleColor: token("ink"), bodyColor: token("muted")
        });
        chart.update("none");
      }
      window.dispatchEvent(new Event("resize"));
    });
    const toggle = document.querySelector(".menu-toggle");
    const projectMenu = document.getElementById(toggle?.getAttribute("aria-controls") || "project-menu");
    const account = document.querySelector(".catalog-account");
    if (account) {
      document.addEventListener("click", e => {
        if (!account.contains(e.target)) account.open = false;
      });
    }
    const menuOpen = () => toggle?.getAttribute("aria-expanded") === "true";
    function menu(open) {
      if (!toggle || menuOpen() === open) return;
      toggle.setAttribute("aria-expanded", String(open));
      toggle.textContent = open ? "Закрыть" : "Меню";
    }
    if (toggle) {
      toggle.addEventListener("click", () => menu(!menuOpen()));
      if (projectMenu) {
        document.addEventListener("click", e => {
          if (!menuOpen() || toggle.contains(e.target)) return;
          if (!projectMenu.contains(e.target)) return menu(false);
          const link = e.target.closest?.("a[href]");
          if (link && !e.defaultPrevented && !(e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) &&
              !link.hasAttribute("download") && (!link.target || link.target === "_self")) menu(false);
          // Follow the normal link, including same-page hashes. No scrolling here.
        });
      }
      window.addEventListener("resize", () => {
        // Collapse stale mobile state if the desktop menu becomes visible.
        if (menuOpen() && getComputedStyle(toggle).display === "none") menu(false);
      });
      window.addEventListener("pageshow", e => { if (e.persisted) menu(false); });
    }
    document.addEventListener("keydown", e => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      if (menuOpen()) {
        const restoreFocus = toggle.contains(document.activeElement) || projectMenu?.contains(document.activeElement);
        menu(false);
        if (restoreFocus) toggle.focus({preventScroll:true});
      }
      if (account?.open) {
        account.open = false;
        account.querySelector("summary").focus({preventScroll:true});
      }
      document.querySelector(".period")?.removeAttribute("open");
    });
    document.querySelectorAll("[data-score]").forEach(el => el.style.setProperty("--score", el.dataset.score + "%"));
    const board = document.querySelector("[data-colors]");
    if (board) {
      for (const pair of board.dataset.colors.split(";")) {
        const [key, value] = pair.split(":");
        if (key && value) board.style.setProperty("--" + key, value);
      }
    }
    document.querySelectorAll("[data-filter]").forEach(filters);
    const project = document.getElementById("new-project");
    if (project) {
      const provider = project.elements.provider;
      function selectProvider() {
        const t1 = provider.value === "t1code";
        project.querySelector("[data-github]").hidden = t1;
        for (const field of project.querySelectorAll("[data-t1]")) {
          field.hidden = !t1;
          const input = field.querySelector("input");
          if (input) {
            input.disabled = !t1;
            input.required = t1;
          }
        }
      }
      provider.addEventListener("change", selectProvider);
      selectProvider();
    }
    const scoring = document.getElementById("scoring-policy");
    if (scoring) {
      const reveal = () => { if (location.hash === "#scoring-policy") scoring.open = true; };
      window.addEventListener("hashchange", reveal);
      reveal();
    }
    if (document.querySelector("#colors form")) palette();
    if (document.querySelector("#messages form")) messages();
  });

  function filters(nav) {
    const items = [...document.querySelectorAll(nav.dataset.filter)];
    if (!items.length && nav.dataset.filter === ".board-card") return;
    nav.hidden = false;
    nav.addEventListener("click", event => {
      const button = event.target.closest("button");
      if (!button) return;
      const tag = button.dataset.tag;
      nav.querySelectorAll("button").forEach(b => b.setAttribute("aria-pressed", String(b === button)));
      for (const item of items) {
        const tags = item.dataset.tags || item.querySelector("[data-status]").dataset.status;
        item.hidden = Boolean(tag && !tags.split(" ").includes(tag));
      }
      document.querySelector("[data-no-match]").hidden = items.some(item => !item.hidden) || !tag;
      for (const col of document.querySelectorAll(".board-column")) {
        col.querySelector(".board-count").textContent = col.querySelectorAll(".board-card:not([hidden])").length;
      }
    });
  }

  function palette() {
    const panel = document.querySelector("#colors");
    for (const row of panel.querySelectorAll(".color-row")) {
      const [hex, picker] = row.querySelectorAll("input");
      function update(value) {
        hex.value = value.toUpperCase();
        picker.value = value;
        panel.style.setProperty("--" + hex.name, value);
      }
      picker.oninput = () => update(picker.value);
      hex.oninput = () => { if (hex.validity.valid) update(hex.value); };
      panel.querySelector("[data-reset]").addEventListener("click", () => update(hex.dataset.default));
      update(hex.value);
    }
  }

  function messages() {
    const panel = document.querySelector("#messages");
    const select = panel.querySelector("select");
    const sample = { pr_number: "142", pr_title: "Исправить проверку доступа", project: "Orbit API",
      author: "dev_author", reviewer: "reviewer", deadline: "30.12.2026 19:00 UTC", pr_url: "https://git.example.org/orbit/api/pulls/142" };
    let field;
    function preview() {
      const pattern = field.value.trim();
      const rest = pattern.replace(/\{\{(\w+)\}\}/g, (tag, key) => Object.hasOwn(sample, key) ? "" : tag);
      field.setCustomValidity(/\{\{|\}\}/.test(rest) ? "Проверьте переменные сообщения" : "");
      panel.querySelector("output").textContent = pattern
        ? pattern.replace(/\{\{(\w+)\}\}/g, (tag, key) => Object.hasOwn(sample, key) ? sample[key] : tag)
        : select.selectedOptions[0].textContent + "\n#" + sample.pr_number + " — " + sample.pr_title + "\n" + sample.project + " · @" + sample.author;
    }
    function choose() {
      for (const input of panel.querySelectorAll("textarea")) {
        input.parentElement.hidden = input.name !== select.value;
        if (!input.parentElement.hidden) field = input;
      }
      preview();
    }
    select.onchange = choose;
    panel.addEventListener("input", preview);
    panel.addEventListener("invalid", e => {
      if (e.target.matches("textarea") && e.target !== field) {
        select.value = e.target.name;
        choose();
      }
    }, true);
    panel.querySelectorAll("[data-variable]").forEach(button => {
      button.onclick = () => {
        if (field.value.length + button.textContent.length - (field.selectionEnd - field.selectionStart) > field.maxLength) return;
        field.setRangeText(button.textContent, field.selectionStart, field.selectionEnd, "end");
        field.focus();
        preview();
      };
    });
    panel.querySelector("[data-reset]").onclick = () => { field.value = ""; preview(); };
    choose();
  }
})();
