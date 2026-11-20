// The dashboard works without this file. It adds two conveniences:
// copy buttons, and closing a confirm popover with Escape or an outside click.

document.addEventListener("click", async (event) => {
  const button = event.target.closest("[data-copy]");
  if (button) {
    const source = document.getElementById(button.dataset.copy);
    if (!source) return;
    try {
      await navigator.clipboard.writeText(source.textContent);
      const label = button.querySelector("span") || button;
      const before = label.textContent;
      label.textContent = "Copied";
      setTimeout(() => (label.textContent = before), 1400);
    } catch {
      // Clipboard access was refused: select the text so Ctrl+C works.
      const range = document.createRange();
      range.selectNodeContents(source);
      const selection = getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
    }
    return;
  }
  for (const open of document.querySelectorAll("details.confirm[open]")) {
    if (!open.contains(event.target)) open.removeAttribute("open");
  }
});

document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape") return;
  for (const open of document.querySelectorAll("details.confirm[open]")) {
    open.removeAttribute("open");
    open.querySelector("summary")?.focus();
  }
});

for (const button of document.querySelectorAll("[data-copy]")) button.hidden = false;
