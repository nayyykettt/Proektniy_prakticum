(function () {
  "use strict";
  // Enhance the original details and forms in place: native validation,
  // submits (including no-JS), revision tokens and card ordering stay intact.
  const mobile = window.matchMedia("(max-width: 760px)");
  const dialogs = [...document.querySelectorAll("details[data-board-overlay]")];
  if (dialogs.length) {
    const scrim = document.createElement("button");
    scrim.type = "button";
    scrim.className = "board-modal-scrim";
    scrim.setAttribute("aria-label", "Закрыть диалог");
    scrim.tabIndex = -1;
    scrim.hidden = true;
    document.body.append(scrim);

    // A rejected card edit already has a server-rendered error and an open
    // editor. Keep that same message visible in the overlay, never duplicate it.
    const errorOwner = dialogs.find(d => d.open && d.classList.contains("board-card-editor"));
    const error = errorOwner && document.querySelector(".page .alert.err[role=alert]");
    const marker = error && document.createComment("board form message");
    if (error) error.before(marker);
    let active;
    function positionMenu() {
      if (!active || active.dataset.boardOverlay !== "popover" || mobile.matches) return;
      const form = active.querySelector(".board-form");
      const rect = active.querySelector("summary").getBoundingClientRect();
      const gutter = 12, gap = 8;
      const left = Math.min(innerWidth - form.offsetWidth - gutter, Math.max(gutter, rect.right - form.offsetWidth));
      const top = Math.min(Math.max(gutter, innerHeight - form.offsetHeight - gutter), Math.max(gutter, rect.bottom + gap));
      form.style.setProperty("--board-pop-left", left + "px");
      form.style.setProperty("--board-pop-top", top + "px");
    }
    function hideModal(restoreFocus) {
      if (!active) return;
      const dialog = active;
      active = undefined;
      delete dialog.dataset.boardDialog;
      const modal = dialog.querySelector(".board-form");
      modal.removeAttribute("role");
      modal.removeAttribute("aria-modal");
      modal.removeAttribute("aria-labelledby");
      if (error && modal.contains(error)) marker.after(error);
      document.body.classList.remove("board-dialog-open");
      scrim.hidden = true;
      if (restoreFocus) dialog.querySelector("summary").focus({preventScroll: true});
    }
    function openModal(dialog) {
      if (active === dialog) return;
      hideModal(false);
      for (const other of dialogs) if (other !== dialog) other.open = false;
      active = dialog;
      dialog.dataset.boardDialog = "";
      const modal = dialog.querySelector(".board-form");
      modal.setAttribute("role", "dialog");
      modal.setAttribute("aria-modal", "true");
      modal.setAttribute("aria-labelledby", modal.querySelector(".board-dialog-head h2").id);
      document.body.classList.add("board-dialog-open");
      scrim.dataset.kind = dialog.dataset.boardOverlay;
      scrim.hidden = false;
      if (error && dialog === errorOwner) modal.querySelector(".board-dialog-head").after(error);
      positionMenu();
      modal.scrollTop = 0;
      modal.querySelector(".board-dialog-head button").focus({preventScroll: true});
    }
    function closeModal() {
      if (!active) return;
      active.open = false;
      hideModal(true);
    }
    dialogs.forEach((dialog, i) => {
      const modal = dialog.querySelector(".board-form");
      if (!modal) return;
      const head = document.createElement("div");
      head.className = "board-dialog-head";
      const kind = document.createElement("span");
      kind.className = "board-dialog-kind";
      kind.textContent = dialog.dataset.boardOverlay === "popover" ? "Раскрывающийся список" : "Боковая панель";
      const title = document.createElement("h2");
      title.id = "board-dialog-title-" + i;
      title.textContent = dialog.classList.contains("board-column-menu")
        ? "Столбец «" + dialog.closest("[data-column]").querySelector("h2").textContent + "»"
        : dialog.classList.contains("board-card-editor")
          ? dialog.querySelector(".board-card-title").textContent
          : dialog.querySelector("summary").textContent.replace(/^\s*\+\s*/, "").trim();
      const context = document.createElement("p");
      context.className = "board-dialog-context";
      context.textContent = dialog.dataset.context;
      const close = document.createElement("button");
      close.type = "button";
      close.setAttribute("aria-label", "Закрыть диалог");
      close.textContent = "×";
      close.addEventListener("click", closeModal);
      head.append(kind, close, title, context);
      modal.prepend(head);
      const meta = dialog.querySelector("summary .board-card-meta");
      if (meta && meta.querySelector(".board-card-status")) head.after(meta.cloneNode(true));
      const submit = modal.querySelector("button[value=card-add], button[value=column-add], button[value=issue-link]");
      if (submit) {
        const actions = document.createElement("div");
        actions.className = "row-actions";
        const cancel = document.createElement("button");
        cancel.type = "button";
        cancel.className = "btn btn-outline";
        cancel.textContent = dialog.classList.contains("board-create") ? "Закрыть" : "Отмена";
        cancel.addEventListener("click", closeModal);
        submit.before(actions);
        actions.append(submit, cancel);
      }
      dialog.addEventListener("toggle", () => {
        if (dialog.open) openModal(dialog);
        else if (active === dialog) hideModal(true);
      });
    });
    scrim.addEventListener("click", closeModal);
    window.addEventListener("resize", positionMenu);
    const opened = dialogs.find(d => d.open);
    if (opened) openModal(opened);
    document.addEventListener("keydown", event => {
      if (!active) return;
      if (event.key === "Escape") {
        event.preventDefault();
        closeModal();
      } else if (event.key === "Tab") {
        const focusables = [...active.querySelector(".board-form").querySelectorAll("button, input:not([type=hidden]), select, textarea, a[href]")].filter(el => !el.disabled && !el.hidden && el.tabIndex >= 0);
        if (!focusables.length) return;
        const first = focusables[0], last = focusables[focusables.length - 1];
        if (event.shiftKey && document.activeElement === first) {
          event.preventDefault();
          last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
          event.preventDefault();
          first.focus();
        }
      }
    });
  }
  const scroll = document.querySelector(".board-scroll");
  const form = document.querySelector(".board-move-form");
  if (!scroll || !form) return;

  const track = scroll.querySelector(".board-track");
  track.setAttribute("data-draggable", "");
  let drag;

  function clearDrop(state) {
    state.column?.removeAttribute("data-drop");
    state.marker?.removeAttribute("data-drop");
    state.column = null;
    state.marker = null;
    state.before = "";
  }

  function showDrop(state) {
    clearDrop(state);
    const column = document.elementFromPoint(state.x, state.y)?.closest("[data-column]");
    if (!column || !track.contains(column)) return;

    const cards = column.querySelector(".board-cards");
    const before = [...cards.querySelectorAll("[data-card]:not([hidden])")].find(card => {
      const rect = card.getBoundingClientRect();
      return card !== state.card && state.y < rect.top + rect.height / 2;
    });
    state.column = column;
    state.before = before?.dataset.card || "";
    state.marker = before || cards;
    column.setAttribute("data-drop", "");
    state.marker.setAttribute("data-drop", "");
  }

  function scrollDrag() {
    if (!drag?.preview) return;
    const bounds = scroll.getBoundingClientRect();
    const edge = 36;
    const previous = scroll.scrollLeft;
    if (drag.x >= bounds.left && drag.x < bounds.left + edge) scroll.scrollLeft -= 10;
    if (drag.x <= bounds.right && drag.x > bounds.right - edge) scroll.scrollLeft += 10;
    if (previous !== scroll.scrollLeft) showDrop(drag);
    drag.frame = requestAnimationFrame(scrollDrag);
  }

  track.addEventListener("pointerdown", event => {
    const grip = event.target.closest(".board-grip");
    if (!grip || !event.isPrimary || event.button !== 0) return;

    drag = {
      id: event.pointerId,
      grip,
      card: grip.closest("[data-card]"),
      startX: event.clientX,
      startY: event.clientY,
    };
    grip.setPointerCapture(event.pointerId);
  });

  track.addEventListener("pointermove", event => {
    if (drag?.id !== event.pointerId) return;
    drag.x = event.clientX;
    drag.y = event.clientY;

    if (!drag.preview) {
      if (Math.hypot(drag.x - drag.startX, drag.y - drag.startY) < 6) return;
      drag.preview = document.createElement("div");
      drag.preview.className = "board-drag-preview";
      drag.preview.setAttribute("aria-hidden", "true");
      drag.preview.textContent = drag.card.querySelector(".board-card-title").textContent;
      document.body.append(drag.preview);
      drag.card.setAttribute("data-dragging", "");
      drag.frame = requestAnimationFrame(scrollDrag);
    }
    drag.preview.style.transform = `translate(${drag.x + 12}px, ${drag.y + 12}px)`;
    showDrop(drag);
  });

  function finish(state, drop) {
    drag = undefined;
    if (!state.preview) return;

    const column = state.column?.dataset.column;
    const before = state.before;
    cancelAnimationFrame(state.frame);
    clearDrop(state);
    state.preview.remove();
    state.card.removeAttribute("data-dragging");
    if (state.grip.hasPointerCapture(state.id)) state.grip.releasePointerCapture(state.id);
    if (!drop || !column) return;

    form.elements.card.value = state.card.dataset.card;
    form.elements.column.value = column;
    form.elements.before.value = before;
    form.requestSubmit();
  }

  for (const type of ["pointerup", "pointercancel", "lostpointercapture"]) {
    track.addEventListener(type, event => {
      if (drag?.id !== event.pointerId) return;
      if (event.type === "pointerup" && drag.preview) {
        drag.x = event.clientX;
        drag.y = event.clientY;
        showDrop(drag);
      }
      finish(drag, event.type === "pointerup");
    });
  }

  track.addEventListener("click", event => {
    const grip = event.target.closest(".board-grip");
    if (!grip || event.detail !== 0) return;
    const editor = grip.closest("[data-card]").querySelector(".board-card-editor");
    editor.open = true;
    editor.querySelector("select").focus();
  });

  document.addEventListener("keydown", event => {
    if (event.key === "Escape" && drag?.preview) finish(drag, false);
  });
})();
