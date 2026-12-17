package metrics

import (
	"strings"

	"teampulse/internal/domain"
)

var botMarkers = []string{"[bot]", "dependabot", "renovate", "github-actions", "gitlab-bot", "snyk-bot", "greenkeeper", "semantic-release-bot"}

// IsBot распознаёт автоматические учётные записи (обновление зависимостей, CI).
// Их активность не является работой команды и искажает метрики.
func IsBot(a domain.Author) bool {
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
		if bots[mr.AuthorID] {
			continue
		}
		// Время из API могло относиться к боту или к автору после объединения.
		mr.FirstReviewAt = nil
		mr.Comments = 0
		reviews := mr.Reviews[:0:0]
		for _, r := range mr.Reviews {
			if r.AuthorID != 0 && (mr.MergedAt == nil || !r.At.After(*mr.MergedAt)) &&
				!bots[r.AuthorID] && r.AuthorID != mr.AuthorID && !r.At.Before(mr.CreatedAt) {
				if mr.FirstReviewAt == nil || r.At.Before(*mr.FirstReviewAt) {
					mr.FirstReviewAt = &r.At
				}
				mr.Comments += r.Comments
				reviews = append(reviews, r)
			}
		}
		mr.Reviews = reviews
		out.MergeRequests = append(out.MergeRequests, mr)
	}
	return &out
}
