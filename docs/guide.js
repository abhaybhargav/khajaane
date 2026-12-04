"use strict";

const root = document.documentElement;
const appearance = document.querySelector("#appearance");
const preferences = ["system", "light", "dark"];

try {
  const saved = localStorage.getItem("khajaane-guide-theme");
  if (preferences.includes(saved)) appearance.value = saved;
} catch {
  // The guide still works with storage disabled.
}

function applyTheme() {
  if (appearance.value === "system") delete root.dataset.theme;
  else root.dataset.theme = appearance.value;
}

applyTheme();
appearance.addEventListener("change", () => {
  applyTheme();
  try {
    localStorage.setItem("khajaane-guide-theme", appearance.value);
  } catch {
    // Apply the selection for the current page.
  }
});

if (navigator.clipboard) {
  for (const block of document.querySelectorAll(".guide pre")) {
    const code = block.querySelector("code");
    if (!code) continue;

    const wrapper = document.createElement("div");
    wrapper.className = "code-block";
    block.before(wrapper);
    wrapper.append(block);

    const button = document.createElement("button");
    button.type = "button";
    button.className = "copy";
    button.textContent = "Copy";
    button.setAttribute("aria-label", "Copy code");
    button.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(code.textContent.trimEnd());
        button.textContent = "Copied";
      } catch {
        button.textContent = "Select code to copy";
      }
      setTimeout(() => { button.textContent = "Copy"; }, 1800);
    });
    wrapper.append(button);
  }
}
