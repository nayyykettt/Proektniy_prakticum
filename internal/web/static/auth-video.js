(function () {
  const video = document.querySelector('.auth-art video');
  if (!video) return;

  const motion = matchMedia('(width > 1150px) and (prefers-reduced-motion: no-preference)');
  const root = document.documentElement;
  let finished = false;
  let failed = false;
  let playingRequest = null;
  let retryAfterPending = false;

  const allowed = () => motion.matches && root.dataset.theme !== 'dark';

  function showPoster() {
    delete video.dataset.playing;
    video.hidden = true;
  }

  function updateVideo() {
    if (!allowed()) {
      // Keep the position on a temporary resize/reduced-motion change: never restart the turn.
      video.pause();
      showPoster();
      return;
    }
    if (failed) return;
    if (finished || video.ended) {
      video.hidden = false;
      video.dataset.playing = '';
      return;
    }
    if (!video.hasAttribute('src')) video.src = video.dataset.src;
    video.hidden = false;
    if (!video.paused) return;
    if (playingRequest) {
      retryAfterPending = true;
      return;
    }

    const request = video.play();
    playingRequest = request;
    request.catch(error => {
      // A resize may have cancelled play intentionally; the poster is already visible.
      if (error.name !== 'AbortError' && allowed()) {
        failed = true;
        showPoster();
      }
    }).finally(() => {
      if (playingRequest === request) {
        playingRequest = null;
        if (retryAfterPending) {
          retryAfterPending = false;
          if (allowed() && !failed && !finished) updateVideo();
        }
      }
    });
  }

  video.addEventListener('playing', () => {
    if (allowed()) video.dataset.playing = '';
  });
  video.addEventListener('ended', () => {
    // A one-way turn. The media element itself retains the final frame; no rewind/loop.
    finished = true;
    if (allowed()) {
      video.hidden = false;
      video.dataset.playing = '';
    }
  });
  video.addEventListener('error', () => {
    failed = true;
    showPoster();
  });
  motion.addEventListener('change', updateVideo);
  new MutationObserver(updateVideo).observe(root, {attributes: true, attributeFilter: ['data-theme']});
  updateVideo();
})();
