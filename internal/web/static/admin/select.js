// Sutra UI dropdown. The native <select> stays in the page as the source of
// truth (value, options, change events); only its appearance is replaced.
(() => {
  let open = null; // the dropdown whose menu is showing

  function enhance(select) {
    const label = select.closest("label");
    const name = label ? label.firstChild.textContent.trim() : "Media";
    const trigger = document.createElement("button");
    trigger.type = "button";
    trigger.className = "su-select";
    trigger.setAttribute("role", "combobox");
    trigger.setAttribute("aria-haspopup", "listbox");
    trigger.setAttribute("aria-expanded", "false");
    const menu = document.createElement("div");
    menu.id = `${select.id}-menu`;
    menu.className = "su-menu";
    menu.setAttribute("role", "listbox");
    menu.setAttribute("aria-label", name);
    trigger.setAttribute("aria-controls", menu.id);
    select.before(trigger);
    select.classList.add("su-native");
    select.tabIndex = -1;
    select.setAttribute("aria-hidden", "true");

    let active = 0;
    let typed = "";
    let typedTimer;

    function sync() {
      const text = select.selectedOptions[0]?.textContent || "Select";
      const value = document.createElement("span");
      value.textContent = text;
      trigger.replaceChildren(value);
      trigger.setAttribute("aria-label", `${name}: ${text}`);
      trigger.disabled = select.disabled;
      if (open === api) render();
    }

    function highlight(index) {
      active = Math.max(0, Math.min(index, menu.children.length - 1));
      [...menu.children].forEach((row, i) => row.classList.toggle("active", i === active));
      const row = menu.children[active];
      if (!row) return;
      trigger.setAttribute("aria-activedescendant", row.id);
      row.scrollIntoView({ block: "nearest" });
    }

    function render() {
      menu.replaceChildren(...[...select.options].map((option, i) => {
        const row = document.createElement("div");
        row.id = `${menu.id}-${i}`;
        row.className = "su-option";
        row.setAttribute("role", "option");
        row.setAttribute("aria-selected", String(i === select.selectedIndex));
        row.textContent = option.textContent;
        row.onpointermove = () => highlight(i);
        row.onclick = () => choose(i);
        return row;
      }));
      highlight(active);
    }

    function place() {
      const box = trigger.getBoundingClientRect();
      const below = window.innerHeight - box.bottom;
      const up = below < Math.min(menu.scrollHeight, 240) && box.top > below;
      menu.style.left = `${box.left}px`;
      menu.style.width = `${box.width}px`;
      menu.style.maxHeight = `${Math.min(320, up ? box.top : below) - 4}px`;
      menu.style.top = up ? "auto" : `${box.bottom}px`;
      menu.style.bottom = up ? `${window.innerHeight - box.top}px` : "auto";
    }

    function show() {
      if (open || select.disabled) return;
      open = api;
      active = select.selectedIndex;
      document.body.append(menu);
      render();
      place();
      highlight(active);
      trigger.setAttribute("aria-expanded", "true");
    }

    function hide() {
      if (open !== api) return;
      open = null;
      menu.remove();
      trigger.setAttribute("aria-expanded", "false");
      trigger.removeAttribute("aria-activedescendant");
    }

    function choose(index) {
      const changed = index !== select.selectedIndex;
      select.selectedIndex = index;
      hide();
      sync();
      trigger.focus();
      if (changed) select.dispatchEvent(new Event("change", { bubbles: true }));
    }

    trigger.onclick = () => (open === api ? hide() : show());
    trigger.onblur = () => hide();
    menu.onpointerdown = (e) => e.preventDefault(); // keep focus on the trigger
    trigger.onkeydown = (e) => {
      const isOpen = open === api;
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (!isOpen) show();
        else highlight(active + (e.key === "ArrowDown" ? 1 : -1));
      } else if (isOpen && (e.key === "Home" || e.key === "End")) {
        e.preventDefault();
        highlight(e.key === "Home" ? 0 : menu.children.length - 1);
      } else if (isOpen && (e.key === "Enter" || e.key === " ")) {
        e.preventDefault();
        choose(active);
      } else if (isOpen && e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        hide();
      } else if (isOpen && e.key === "Tab") {
        hide();
      } else if (e.key.length === 1 && e.key !== " " && !e.metaKey && !e.ctrlKey) {
        show();
        clearTimeout(typedTimer);
        typed += e.key.toLowerCase();
        typedTimer = setTimeout(() => (typed = ""), 600);
        const match = [...select.options].findIndex((o) => o.textContent.trim().toLowerCase().startsWith(typed));
        if (match >= 0) highlight(match);
      }
    };

    // Scripts set .value directly and rebuild options; neither fires an event.
    for (const prop of ["value", "selectedIndex", "disabled"]) {
      const native = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, prop);
      Object.defineProperty(select, prop, {
        get: () => native.get.call(select),
        set: (v) => {
          native.set.call(select, v);
          sync();
        },
      });
    }
    new MutationObserver(sync).observe(select, { childList: true, subtree: true, characterData: true });
    select.addEventListener("change", sync);

    const api = { hide, menu, trigger };
    sync();
  }

  document.querySelectorAll("select").forEach(enhance);

  document.addEventListener("pointerdown", (e) => {
    if (open && !open.menu.contains(e.target) && !open.trigger.contains(e.target)) open.hide();
  });
  document.addEventListener("scroll", (e) => {
    if (open && e.target !== open.menu) open.hide();
  }, true);
  window.addEventListener("resize", () => open?.hide());
})();
