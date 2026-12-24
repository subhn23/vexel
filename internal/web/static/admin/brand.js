// Applies the white-label name and logo. Safe to call again after a change.
(() => {
  const title = document.title;
  const original = new Map();
  const remember = (n) => {
    if (!original.has(n)) original.set(n, { nodes: [...n.childNodes], hidden: n.classList.contains("hidden") });
    return original.get(n);
  };

  // One image per theme; CSS shows the one that matches.
  const logoImg = (theme, version) => {
    const img = document.createElement("img");
    img.src = `/brand/logo?theme=${theme}&v=${encodeURIComponent(version)}`;
    img.className = `logo-${theme}`;
    img.alt = "";
    return img;
  };

  window.applyBranding = async () => {
    const res = await fetch("/api/branding");
    const data = await res.json();
    const { name, logo, logoFile } = data;
    // A new query string makes the browser fetch the saved colour again.
    const theme = document.getElementById("brandTheme");
    if (theme) theme.href = `/brand/theme.css?c=${encodeURIComponent(data.color)}`;
    document.title = name ? `${title} · ${name}` : title;
    document.querySelectorAll("[data-brand]").forEach((n) => {
      const was = remember(n);
      if (name) n.textContent = name;
      else n.replaceChildren(...was.nodes);
      n.classList.toggle("hidden", !name && was.hidden);
    });
    document.querySelectorAll("[data-brand-logo]").forEach((n) => {
      const was = remember(n);
      if (logo) n.replaceChildren(logoImg("light", logoFile), logoImg("dark", logoFile));
      else n.replaceChildren(...was.nodes);
      n.classList.toggle("hidden", !logo && was.hidden);
    });
    document.querySelectorAll("[data-logo-preview]").forEach((n) => {
      const theme = n.dataset.logoPreview;
      if (logo) n.replaceChildren(logoImg(theme, logoFile));
      else n.textContent = "No logo";
      const remove = document.querySelector(`[data-logo-remove="${theme}"]`);
      if (remove) remove.disabled = !data.uploaded[theme];
    });
    return data;
  };
  window.applyBranding().catch(() => {});
})();
