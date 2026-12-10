(function () {
  const video = document.querySelector('.auth-art video');
  const motion = matchMedia('(width > 1080px) and (prefers-reduced-motion: no-preference)');

  function updateVideo() {
    if (motion.matches) {
      video.hidden = false;
      video.src = video.dataset.src;
    } else if (video.hasAttribute('src')) {
      video.hidden = true;
      video.removeAttribute('src');
      video.load();
    }
  }

  video.addEventListener('error', () => { video.hidden = true; });
  motion.addEventListener('change', updateVideo);
  updateVideo();
})();
