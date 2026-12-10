(function () {
  "use strict";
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
    const before = [...cards.querySelectorAll("[data-card]")].find(card => {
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
