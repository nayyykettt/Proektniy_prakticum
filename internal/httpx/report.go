package httpx

import (
	"fmt"
	"net/http"
	"net/url"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/report"
)

// ServeReport отдаёт сохранённый отчёт в запрошенном формате как файл.
func ServeReport(w http.ResponseWriter, r *http.Request, a *app.App, defaultFormat string) error {
	rid, err := PathID(r, "rid")
	if err != nil {
		return err
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = defaultFormat
	}
	ctype, ok := report.Formats[format]
	if !ok {
		return fmt.Errorf("%w: формат должен быть html, md, csv или json", domain.ErrInvalid)
	}
	d, _, err := a.LoadReport(r.Context(), rid)
	if err != nil {
		return err
	}
	// The standalone report is script-free. Forward only the display preference;
	// missing/invalid values leave selection to the browser's color scheme.
	if format == "html" {
		if theme, err := r.Cookie("tp-report-theme"); err == nil && (theme.Value == "dark" || theme.Value == "light") {
			d.ScreenTheme = theme.Value
		}
	}
	body, err := report.Bytes(d, format)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", ctype)
	if format == "html" && r.URL.Query().Get("download") != "1" {
		// Самодостаточный HTML со встроенными стилями и шрифтами.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; font-src data:; img-src data:")
	} else {
		// filename* (RFC 6266) — корректная передача кириллицы в имени файла.
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="report.%s"; filename*=UTF-8''%s`,
			format, url.PathEscape(report.Filename(d, format))))
	}
	_, err = w.Write(body)
	return err
}
