const authSwitch = document.querySelector('.auth-switch');
const selection = authSwitch.querySelector('.auth-selection');
const activeTab = authSwitch.querySelector('[aria-current]');
const otherTab = authSwitch.querySelector('a:not([aria-current])');
const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');

let drag;
let settling = false;

function resetSelection() {
  selection.removeAttribute('data-moving');
  selection.style.removeProperty('transform');
  selection.style.removeProperty('width');
  settling = false;
}

function selectionTrack() {
  const from = activeTab.getBoundingClientRect();
  const to = otherTab.getBoundingClientRect();
  return {
    fromX: from.left - authSwitch.getBoundingClientRect().left,
    fromWidth: from.width,
    toWidth: to.width,
    travel: to.left - from.left,
  };
}

function selectionPosition(state, progress) {
  return {
    transform: `translateX(${state.fromX + state.travel * progress}px)`,
    width: `${state.fromWidth + (state.toWidth - state.fromWidth) * progress}px`,
  };
}

authSwitch.addEventListener('pointerdown', event => {
  if (settling || !event.isPrimary || event.button !== 0 || !activeTab.contains(event.target)) return;

  const track = selectionTrack();
  const grip = (event.clientX - authSwitch.getBoundingClientRect().left - track.fromX) / track.fromWidth;
  drag = {
    ...track,
    id: event.pointerId,
    startX: event.clientX,
    pointerTravel: track.travel + (track.toWidth - track.fromWidth) * grip,
    progress: 0,
    moving: false,
  };
  activeTab.setPointerCapture(event.pointerId);
});

window.addEventListener('pointermove', event => {
  if (drag?.id !== event.pointerId) return;

  const distance = event.clientX - drag.startX;
  if (!drag.moving && Math.abs(distance) < 5) return;

  drag.moving = true;
  drag.progress = Math.max(0, Math.min(1, distance / drag.pointerTravel));
  selection.setAttribute('data-moving', '');
  Object.assign(selection.style, selectionPosition(drag, drag.progress));
});

function settleSelection(state, switchMode) {
  const start = selectionPosition(state, state.progress);
  const destination = selectionPosition(state, switchMode ? 1 : 0);
  settling = true;
  selection.setAttribute('data-moving', '');
  Object.assign(selection.style, start);

  function finish() {
    if (switchMode) {
      Object.assign(selection.style, destination);
      location.assign(otherTab.href);
    } else {
      resetSelection();
    }
  }

  if (reducedMotion.matches || start.transform === destination.transform) {
    // Leave the captured pointer's click in this document before changing modes.
    setTimeout(finish, 0);
    return;
  }
  const animation = selection.animate([start, destination], {
    duration: 220,
    easing: 'ease-out',
    fill: 'forwards',
  });
  animation.onfinish = () => {
    finish();
    animation.cancel();
  };
}

function finishDrag(event) {
  if (drag?.id !== event.pointerId) return;

  const state = drag;
  drag = undefined;
  if (state.moving) settleSelection(state, event.type === 'pointerup' && state.progress >= 0.5);
}

window.addEventListener('pointerup', finishDrag);
window.addEventListener('pointercancel', finishDrag);
authSwitch.addEventListener('click', event => {
  if (settling) {
    event.preventDefault();
    return;
  }
  if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || !otherTab.contains(event.target)) return;

  event.preventDefault();
  settleSelection({...selectionTrack(), progress: 0}, true);
});
window.addEventListener('pageshow', event => {
  if (event.persisted) resetSelection();
});
