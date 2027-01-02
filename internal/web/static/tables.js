// На узких экранах строки становятся карточками. Подписи берём из заголовков таблицы.
for (const table of document.querySelectorAll(".table-wrap .t")) {
  const headers = table.tHead?.rows[0]?.cells;
  if (!headers || !table.tBodies.length) continue;
  for (const row of table.tBodies[0].rows) {
    for (const cell of row.cells) {
      cell.dataset.label = headers[cell.cellIndex]?.textContent.trim() || "";
    }
  }
  table.classList.add("cards");
}

// Сортировка по тексту и числовым значениям. Пустые ячейки остаются в конце.
for (const table of document.querySelectorAll(".contributors")) {
  const body = table.tBodies[0];
  if (body.rows.length < 2) continue;
  const headers = [...table.tHead.rows[0].cells];
  for (const header of headers) {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = header.textContent;
    header.replaceChildren(button);
    button.onclick = () => {
      const i = header.cellIndex;
      const up = header.hasAttribute("aria-sort") ? header.getAttribute("aria-sort") !== "ascending" : i === 0;
      headers.forEach(h => h.removeAttribute("aria-sort"));
      header.setAttribute("aria-sort", up ? "ascending" : "descending");
      const rows = [...body.rows].map(row => {
        const text = row.cells[i].textContent.trim();
        const value = i ? parseFloat(text.replace(",", ".")) * (text.includes("дн") ? 24 : 1) : text;
        return {row, value};
      });
      rows.sort((a, b) => {
        if (Number.isNaN(a.value) || Number.isNaN(b.value)) return Number.isNaN(a.value) - Number.isNaN(b.value);
        return (up ? 1 : -1) * (i ? a.value - b.value : a.value.localeCompare(b.value, "ru"));
      });
      body.append(...rows.map(entry => entry.row));
    };
  }
}
