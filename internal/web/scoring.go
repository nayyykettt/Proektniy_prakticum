package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"teampulse/internal/zerocracy"
)

const maxScoringValue = 10000

type scoringField struct {
	Name, Label, Value string
	Min, Max           int
	target             *int
}

type scoringGroup struct {
	Title  string
	Fields []scoringField
}

type scoringForm struct {
	Groups  []scoringGroup
	Labels  string
	Error   string
	Message string
	Action  string
}

func newScoringForm(p *zerocracy.Policy) *scoringForm {
	field := func(name, label string, target *int, min, max int) scoringField {
		return scoringField{name, label, strconv.Itoa(*target), min, max, target}
	}
	groups := []scoringGroup{
		{"Запросы на слияние (MR)", []scoringField{
			field("mr_merged", "Баллы за влитый MR", &p.MRMerged, 0, maxScoringValue),
			field("mr_no_review_penalty", "Штраф за влитие без ревью", &p.MRNoReviewPenalty, -maxScoringValue, 0),
			field("mr_small_bonus", "Бонус за компактный MR", &p.MRSmallBonus, 0, maxScoringValue),
			field("mr_small_lines", "Компактный MR — не больше строк", &p.MRSmallLines, 0, 1000000),
			field("mr_large_penalty", "Штраф за большой MR", &p.MRLargePenalty, -maxScoringValue, 0),
			field("mr_large_lines", "Большой MR — больше строк", &p.MRLargeLines, 1, 1000000),
		}},
		{"Ревью и коммиты", []scoringField{
			field("review", "Баллы за ревью", &p.Review, 0, maxScoringValue),
			field("review_comment", "Баллы за комментарий в ревью", &p.ReviewComment, 0, maxScoringValue),
			field("review_comment_cap", "Лимит комментариев на MR", &p.ReviewCommentCap, 0, maxScoringValue),
			field("commit_linked", "Баллы за коммит со ссылкой на задачу", &p.CommitLinked, 0, maxScoringValue),
			field("commit_linked_per_day", "Лимит таких коммитов на автора в день", &p.CommitLinkedPerDay, 0, maxScoringValue),
		}},
		{"Задачи", []scoringField{
			field("issue_closed", "Баллы за закрытую задачу без весовой метки", &p.IssueClosed, 0, maxScoringValue),
			field("overdue_penalty", "Штраф за просроченную задачу", &p.OverduePenalty, -maxScoringValue, 0),
			field("overdue_days", "Срок до просрочки, дней", &p.OverdueDays, 1, maxScoringValue),
		}},
	}
	labels := make([]string, 0, len(p.LabelPoints))
	for name, points := range p.LabelPoints {
		labels = append(labels, fmt.Sprintf("%s = %d", name, points))
	}
	slices.Sort(labels)
	return &scoringForm{Groups: groups, Labels: strings.Join(labels, "\n")}
}

func readScoringForm(values url.Values) (zerocracy.Policy, *scoringForm) {
	var policy zerocracy.Policy
	form := newScoringForm(&policy)
	form.Labels = values.Get("label_points")
	for _, group := range form.Groups {
		for i := range group.Fields {
			field := &group.Fields[i]
			field.Value = values.Get(field.Name)
			value, err := strconv.Atoi(strings.TrimSpace(field.Value))
			if err != nil || value < field.Min || value > field.Max {
				if form.Error == "" {
					form.Error = fmt.Sprintf("«%s»: введите целое число от %d до %d.", field.Label, field.Min, field.Max)
				}
				continue
			}
			*field.target = value
		}
	}
	if form.Error != "" {
		return policy, form
	}
	if policy.MRSmallLines > policy.MRLargeLines {
		form.Error = "Порог компактного MR должен быть не больше порога большого MR."
		return policy, form
	}
	policy.LabelPoints, form.Error = readLabelPoints(form.Labels)
	return policy, form
}

func readLabelPoints(text string) (map[string]int, string) {
	points := map[string]int{}
	for i, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		sep := strings.LastIndex(line, "=")
		if sep < 0 {
			return nil, fmt.Sprintf("Метки, строка %d: используйте формат «метка = баллы».", i+1)
		}
		label := strings.ToLower(strings.TrimSpace(line[:sep]))
		value, err := strconv.Atoi(strings.TrimSpace(line[sep+1:]))
		if label == "" || err != nil || value < 0 || value > maxScoringValue {
			return nil, fmt.Sprintf("Метки, строка %d: укажите название и целое число от 0 до %d.", i+1, maxScoringValue)
		}
		if _, exists := points[label]; exists {
			return nil, fmt.Sprintf("Метки, строка %d: метка %q уже указана.", i+1, label)
		}
		points[label] = value
	}
	return points, ""
}

func (h *Handler) saveScoring(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, err)
		return
	}
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	filter, _, err := parseFilter(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	policy, draft := readScoringForm(r.PostForm)
	if draft.Error != "" {
		h.analysisPage(w, r, 0, draft)
		return
	}
	data, err := json.Marshal(policy)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.App.Store.SaveScoringPolicy(r.Context(), p.ID, string(data)); err != nil {
		h.fail(w, r, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/projects/%d?%s&msg=scoring#zerocracy", p.ID, filter.Query()), http.StatusSeeOther)
}
