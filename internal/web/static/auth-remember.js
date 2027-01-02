// Share only the opt-in (not password-form fields) with the OAuth entry points.
(() => {
  const checkbox = document.querySelector('.auth-form input[name="remember"]');
  if (!checkbox) return;
  const links = checkbox.closest('.auth-box').querySelectorAll('.auth-social a[href^="/oauth/"]');
  function sync() {
    for (const link of links) {
      const url = new URL(link.href);
      if (checkbox.checked) url.searchParams.set('remember', '1');
      else url.searchParams.delete('remember');
      link.setAttribute('href', url.pathname + url.search + url.hash);
    }
  }
  checkbox.addEventListener('change', sync);
  window.addEventListener('pageshow', sync);
  sync();
})();
