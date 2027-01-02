package metrics

import (
	"strings"

	"teampulse/internal/domain"
)

var botMarkers = []string{"[bot]", "dependabot", "renovate", "github-actions", "gitlab-bot", "snyk-bot", "greenkeeper", "semantic-release-bot"}

// IsBot распознаёт автоматические учётные записи (обновление зависимостей, CI).
// Их активность не является работой команды и искажает метрики.
func IsBot(a domain.Author) bool {
	if a.VerificationSource == "provider_bot" {
		return true
	}
	s := strings.ToLower(a.Name + " " + a.Email + " " + a.Login)
	for _, m := range botMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// WithoutBots возвращает набор данных без активности ботов.
func WithoutBots(ds *domain.Dataset) *domain.Dataset {
	bots := map[int64]bool{}
	for id, a := range ds.Authors {
		if IsBot(a) {
			bots[id] = true
		}
	}

	out := *ds
	out.MergeRequests = nil
	if len(bots) > 0 {
		out.Commits = make([]domain.Commit, 0, len(ds.Commits))
		for _, c := range ds.Commits {
			if !bots[c.AuthorID] {
				out.Commits = append(out.Commits, c)
			}
		}
		out.BoardAwards = nil
		for _, award := range ds.BoardAwards {
			if !bots[award.AuthorID] {
				out.BoardAwards = append(out.BoardAwards, award)
			}
		}
	}
	out.Issues = nil
	for _, issue := range ds.Issues {
		if !bots[issue.AssigneeID] && !IsBot(domain.Author{Login: issue.AssigneeLogin}) {
			out.Issues = append(out.Issues, issue)
		}
	}
	for _, mr := range ds.MergeRequests {
		if bots[mr.AuthorID] || mr.ProviderBot {
			continue
		}
		// Время из API могло относиться к боту или к автору после объединения.
		mr.FirstReviewAt = nil
		reviews := mr.Reviews[:0:0]
		for _, r := range mr.Reviews {
			if r.AuthorID != 0 && !bots[r.AuthorID] && r.AuthorID != mr.AuthorID && !r.At.Before(mr.CreatedAt) {
				reviews = append(reviews, r)
				if r.EventKey != "" && (r.Kind == "approved" || r.Kind == "changes") && (mr.MergedAt == nil || r.At.Before(*mr.MergedAt)) && (mr.FirstReviewAt == nil || r.At.Before(*mr.FirstReviewAt)) {
					at := r.At
					mr.FirstReviewAt = &at
				}
			}
		}
		mr.Reviews = reviews
		out.MergeRequests = append(out.MergeRequests, mr)
	}
	return &out
}
