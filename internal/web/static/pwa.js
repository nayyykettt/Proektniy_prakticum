(() => {
  const tools = document.querySelector(".pwa-tools");
  const color = document.querySelector('meta[name="theme-color"]');
  function reflectTheme() {
    if (document.documentElement.dataset.tpLaunch) return;
    color.content = document.documentElement.dataset.theme === "dark" ? "#0e2639" : "#ffffff";
  }
  reflectTheme();
  new MutationObserver(reflectTheme).observe(document.documentElement, {
    attributes: true, attributeFilter: ["data-theme","data-tp-launch"]
  });

  function action(label) {
    const button = document.createElement("button");
    button.className = "btn btn-outline pwa-action";
    button.type = "button";
    button.textContent = label;
    button.hidden = true;
    tools.append(button);
    return button;
  }
  const install = action("Установить TeamPulse");
  const update = action("Обновить приложение");
  const standalone = matchMedia("(display-mode: standalone), (display-mode: minimal-ui), (display-mode: window-controls-overlay)");
  let installed = navigator.standalone === true;
  let ready = false;
  let promptEvent;

  function installationHelp() {
    const ua = navigator.userAgent;
    if (/Android.*Firefox\//.test(ua)) {
      return "В меню Firefox выберите «Установить» и подтвердите добавление TeamPulse на главный экран.";
    }
    const safari = ua.match(/Version\/(\d+).*Safari\//);
    if (!safari) return "";
    if (/iPhone|iPad|iPod/.test(ua) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1)) {
      return "В Safari выберите «Поделиться» → «На экран „Домой“». Если есть переключатель «Открывать как веб-приложение», включите его. Нажмите «Добавить».";
    }
    if (/Macintosh/.test(ua) && Number(safari[1]) >= 17) {
      return "В Safari на macOS Sonoma или новее выберите «Файл» → «Добавить в Dock» → «Добавить».";
    }
    return "";
  }
  function showInstall() {
    install.hidden = !ready || installed || standalone.matches || !(promptEvent || installationHelp());
  }
  standalone.addEventListener?.("change", showInstall);
  window.addEventListener("beforeinstallprompt", event => {
    event.preventDefault();
    promptEvent = event;
    showInstall();
  });
  window.addEventListener("appinstalled", () => {
    installed = true;
    promptEvent = null;
    showInstall();
  });
  install.addEventListener("click", async () => {
    if (!promptEvent) {
      window.alert(installationHelp());
      return;
    }
    const event = promptEvent;
    promptEvent = null;
    showInstall();
    try {
      await event.prompt();
      if ((await event.userChoice).outcome === "accepted") installed = true;
    } catch {
      window.alert("Браузер не открыл окно установки. Проверьте доступность установки в его меню.");
    }
    showInstall();
  });

  async function activate() {
    if (!window.isSecureContext || !navigator.serviceWorker) return false;
    const service = navigator.serviceWorker;
    const registration = await service.getRegistration("/") || await service.register("/sw.js", {updateViaCache: "none"});
    let refreshing = false;
    service.addEventListener("controllerchange", () => {
      update.hidden = true;
      if (refreshing) location.reload();
    });
    update.addEventListener("click", () => {
      if (!registration.waiting) return;
      refreshing = true;
      update.disabled = true;
      registration.waiting.postMessage("activate-update");
    });
    function watch() {
      const worker = registration.installing;
      if (registration.waiting && registration.active) update.hidden = false;
      if (worker) worker.addEventListener("statechange", () => {
        if (worker.state === "installed" && registration.active) update.hidden = false;
      });
    }
    registration.addEventListener("updatefound", watch);
    watch();
    // Keep the active build usable if fetching a new worker fails.
    if (registration.active && navigator.onLine) registration.update().catch(() => {});
    const {active} = await service.ready;
    return new Promise(resolve => {
      const channel = new MessageChannel();
      channel.port1.onmessage = event => {
        channel.port1.close();
        resolve(event.data === true);
      };
      active.postMessage("check-shell", [channel.port2]);
    });
  }

  window.teamPulseReady = Promise.race([
    activate().catch(() => false),
    new Promise(resolve => setTimeout(() => resolve(false), 15000))
  ]).then(ok => {
    ready = ok;
    showInstall();
    window.dispatchEvent(new CustomEvent("teampulse-ready", {detail: ok}));
    return ok;
  });
})();
