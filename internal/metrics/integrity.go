package metrics

import (
	"fmt"
	"sort"
	"strings"

	"teampulse/internal/domain"
)

// IntegrityReport contains explainable signals about activity, never penalties.
type IntegrityReport struct {
	UnverifiedAuthors int              `json:"unverified_authors"`
	UnverifiedCommits int              `json:"unverified_commits"`
	Version           int              `json:"version"`
	Commits           int              `json:"commits_examined"`
	Signals           []ActivitySignal `json:"signals,omitempty"`
}
type ActivitySignal struct {
	Name        string `json:"name"`
	Count       int    `json:"count"`
	Unit        string `json:"unit"`
	Description string `json:"description"`
}

func inspectActivity(ds *domain.Dataset, p domain.Period, f Filter) IntegrityReport {
	out := IntegrityReport{Version: 1}
	refs := map[string]bool{}
	small := map[string]int{}
	patchShapes := map[string]bool{}
	seen := map[string]bool{}
	unverified := map[int64]bool{}
	var duplicates, noLines, repeatedRefs, churn, reversions, repeatedShapes int
	for _, c := range ds.Commits {
		if c.IsMerge || !p.Contains(c.AuthoredAt) || !f.has(c.AuthorID) || IsBot(ds.Authors[c.AuthorID]) {
			continue
		}
		out.Commits++
		if c.SHA != "" && seen[c.SHA] {
			duplicates++
			continue
		}
		seen[c.SHA] = true
		if !ds.Authors[c.AuthorID].Verified {
			unverified[c.AuthorID] = true
			out.UnverifiedCommits++
		}
		// References in messages are merely text, not proof of their relation to work.
		localRefs := map[string]bool{}
		for _, raw := range issueRefRe.FindAllString(c.Message, -1) {
			ref := strings.ToUpper(raw)
			localRefs[ref] = true
		}
		repeated := false
		for ref := range localRefs {
			key := fmt.Sprintf("%d|%s", c.AuthorID, ref)
			repeated = repeated || refs[key]
			refs[key] = true
		}
		if repeated {
			repeatedRefs++
		}
		n := c.Additions + c.Deletions
		if n == 0 {
			noLines++
		}
		if n >= 100 && min(c.Additions, c.Deletions)*10 >= n*4 {
			churn++
		}
		if n > 0 && n <= 20 {
			small[fmt.Sprintf("%d|%s", c.AuthorID, c.AuthoredAt.UTC().Format("2006-01-02"))]++
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Message)), "revert") {
			reversions++
		}
		var paths []string
		for _, fc := range c.Files {
			if !fc.Excluded && fc.Additions+fc.Deletions > 0 {
				paths = append(paths, fmt.Sprintf("%s:%d:%d", fc.Path, fc.Additions, fc.Deletions))
			}
		}
		if len(paths) > 0 {
			sort.Strings(paths)
			key := fmt.Sprintf("%d|%s", c.AuthorID, strings.Join(paths, "\n"))
			if patchShapes[key] {
				repeatedShapes++
			}
			patchShapes[key] = true
		}
	}
	out.UnverifiedAuthors = len(unverified)
	manySmall := 0
	for _, n := range small {
		if n >= 5 {
			manySmall++
		}
	}
	add := func(name string, n int, unit, description string) {
		if n > 0 {
			out.Signals = append(out.Signals, ActivitySignal{name, n, unit, description})
		}
	}
	add("Повторные SHA", duplicates, "записей", "Одно событие было импортировано несколько раз. Проверьте синхронизацию.")
	add("Повторяющиеся ссылки на задачи", repeatedRefs, "коммитов", "Текстовая ссылка уже встречалась у автора в этом периоде. Проверьте, относятся ли изменения к одному результату.")
	add("Серии мелких коммитов", manySmall, "авторо-дней", "Не менее пяти коммитов объёмом 1–20 строк за сутки UTC. Нормальны при небольших независимых исправлениях.")
	add("Большие замены строк", churn, "коммитов", "Не менее 100 строк, из которых не менее 40% добавлены и 40% удалены. Возможен рефакторинг или форматирование; нужен просмотр diff.")
	add("Сходные формы изменений", repeatedShapes, "коммитов", "У автора уже были те же пути и размеры изменений. Не доказывает совпадение патча.")
	add("Нет учитываемых строк", noLines, "коммитов", "Могут быть бинарные ресурсы, переносы, служебные или исключённые файлы. Это не равно отсутствию работы.")
	add("Отмеченные откаты", reversions, "коммитов", "Сообщение начинается с revert. Причину и эффект отката нужно проверить по истории.")
	return out
}

// TestEvidenceCoverage reports journal records, not independently verified CI.
type TestEvidenceCoverage struct {
	Released int `json:"released"`
	Passed   int `json:"reported_passed"`
	Failed   int `json:"reported_failed"`
	Skipped  int `json:"reported_skipped"`
	Unknown  int `json:"unknown"`
}

func (e *TestEvidenceCoverage) observe(change domain.ReleasedChange) {
	e.Released++
	result := ""
	if change.Evidence != nil {
		result = change.Evidence.Tests
	}
	switch result {
	case "passed":
		e.Passed++
	case "failed":
		e.Failed++
	case "skipped":
		e.Skipped++
	default:
		e.Unknown++
	}
}

// Deduplicate defensively even when the storage schema enforces SHA uniqueness.
func deduplicateGit(ds *domain.Dataset) *domain.Dataset {
	seen := make(map[string]bool, len(ds.Commits))
	var duplicate bool
	for _, c := range ds.Commits {
		if c.SHA != "" && seen[c.SHA] {
			duplicate = true
			break
		}
		seen[c.SHA] = true
	}
	if !duplicate {
		return ds
	}
	out := *ds
	seen = map[string]bool{}
	out.Commits = make([]domain.Commit, 0, len(ds.Commits))
	for _, c := range ds.Commits {
		if c.SHA != "" && seen[c.SHA] {
			continue
		}
		seen[c.SHA] = true
		out.Commits = append(out.Commits, c)
	}
	return &out
}
