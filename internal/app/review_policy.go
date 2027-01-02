package app

import (
	"cmp"
	"math"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
)

type ReviewPolicy struct {
	Factors                                                                     []int
	Hours, Monthly, Extra, PerPR, Reminder                                      int
	Zone, Weekdays, Holidays                                                    string
	Work                                                                        bool
	Start, End                                                                  int
	Top, Count, Minimum, Gap                                                    int
	Load                                                                        float64
	Weights                                                                     [6]float64
	Sizes                                                                       [4]int
	Units                                                                       [5]float64
	ExcludeLate, Penalize, HideFull, Comments                                   bool
	Telegram, NotifyAssign, NotifySoon, NotifyLate, NotifyChange, NotifyManager bool
	Managers                                                                    string
}

func defaultPolicy() ReviewPolicy {
	return ReviewPolicy{
		Factors: []int{5, 10, 30},
		Hours:   24, Monthly: 3, Extra: 12, PerPR: 1, Reminder: 3, Zone: "UTC", Weekdays: "12345", Start: 9, End: 18,
		Top: 3, Count: 3, Load: 6, Minimum: 15, Gap: 10, Weights: [6]float64{30, 20, 10, 10, 20, 10}, Sizes: [4]int{40, 150, 450, 1000}, Units: [5]float64{.5, 1, 2, 3, 5},
		Penalize: true, HideFull: true, Telegram: true, NotifyAssign: true, NotifySoon: true, NotifyLate: true, NotifyChange: true, NotifyManager: true,
	}
}

var reviewZones sync.Map

func (c ReviewPolicy) location() *time.Location {
	if zone, ok := reviewZones.Load(c.Zone); ok {
		return zone.(*time.Location)
	}
	loc, e := time.LoadLocation(c.Zone)
	if e != nil {
		return time.UTC
	}
	reviewZones.Store(c.Zone, loc)
	return loc
}
func (c ReviewPolicy) validate() error {
	_, e := time.LoadLocation(c.Zone)
	if e != nil || c.Zone == "" || c.Zone == "Local" || c.Start < 0 || c.Start >= c.End || c.End > 24 || !strings.ContainsAny(c.Weekdays, "1234567") || strings.Trim(c.Weekdays, "1234567") != "" || len(c.Holidays) > 2048 {
		return invalid("проверьте часовой пояс и расписание")
	}
	if len(c.Managers) > 4096 {
		return invalid("слишком много получателей")
	}
	for _, m := range strings.Split(c.Managers, ",") {
		if strings.TrimSpace(m) != "" && !loginPattern.MatchString(reviewerLogin(m)) {
			return invalid("проверьте логины получателей уведомлений")
		}
	}
	for _, d := range strings.Split(c.Holidays, ",") {
		if strings.TrimSpace(d) != "" {
			if _, e := time.Parse(time.DateOnly, strings.TrimSpace(d)); e != nil {
				return invalid("праздники в формате ГГГГ-ММ-ДД через запятую")
			}
		}
	}
	if c.Hours < 1 || c.Hours > 720 || c.Monthly < 0 || c.Monthly > 100 || c.Extra < 1 || c.Extra > 720 || c.PerPR < 0 || c.PerPR > 100 || c.Reminder < 0 || c.Reminder > 720 || c.Top < 1 || c.Top > 10 || c.Count < 1 || c.Count > 1000 || c.Load <= 0 || c.Load > 10000 || c.Minimum < 0 || c.Minimum > 100 || c.Gap < 0 || c.Gap > 100 {
		return invalid("проверьте лимиты и сроки")
	}
	if c.Factors != nil && len(c.Factors) != 3 {
		return invalid("ожидаются три коэффициента сложности")
	}
	for _, v := range c.Factors {
		if v < 0 || v > 10000 {
			return invalid("коэффициенты сложности должны быть от 0 до 10 000")
		}
	}
	for i, v := range c.Sizes {
		if v < 1 || i > 0 && c.Sizes[i-1] >= v {
			return invalid("пороги должны возрастать")
		}
	}
	for i, v := range c.Units {
		if v <= 0 || v > 10000 || i > 0 && c.Units[i-1] > v {
			return invalid("проверьте единицы нагрузки")
		}
	}
	for _, w := range c.Weights {
		if w < 0 || w > 100 {
			return invalid("вес от 0 до 100")
		}
	}
	if c.Weights[0]+c.Weights[1]+c.Weights[2]+c.Weights[3] == 0 {
		return invalid("нужен вес компетенций")
	}
	return nil
}
func (c ReviewPolicy) worksOn(day time.Time, holidays []string) bool {
	return !c.Work || strings.ContainsRune(c.Weekdays, '1'+rune((int(day.Weekday())+6)%7)) && !slices.Contains(holidays, day.Format(time.DateOnly))
}

func (c ReviewPolicy) holidays() []string {
	if c.Holidays == "" {
		return nil
	}
	return strings.Split(strings.ReplaceAll(c.Holidays, " ", ""), ",")
}

func (c ReviewPolicy) deadline(t time.Time, h int) time.Time {
	left := time.Duration(h) * time.Hour
	if !c.Work {
		return t.Add(left).UTC()
	}
	loc := c.location()
	t = t.In(loc)
	holidays := c.holidays()
	for left > 0 {
		y, m, d := t.Date()
		if c.worksOn(t, holidays) {
			start, end := time.Date(y, m, d, c.Start, 0, 0, 0, loc), time.Date(y, m, d, c.End, 0, 0, 0, loc)
			if t.Before(start) {
				t = start
			}
			if end.After(t) {
				if left <= end.Sub(t) {
					return t.Add(left).UTC()
				}
				left -= end.Sub(t)
			}
		}
		t = time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	}
	return t.UTC()
}

type Profile struct {
	Login, Name, Telegram, Team, Status, From, Until, Note, User, Role string
	MaxReviews                                                         int
	MaxLoad                                                            float64
	Disabled                                                           bool
}
type Member struct {
	Profile
	UserID                   int64 `json:",omitempty"` // immutable TeamPulse account identifier; never supplied by a client
	GitID, Chat, TGUser      int64
	Token                    string
	Expires                  time.Time
	Periods, DisabledPeriods []Absence
	DisabledFrom             time.Time
}
type Absence struct{ From, To time.Time }

func (d *Member) unavailable(now, end time.Time, c ReviewPolicy) bool {
	if d.Disabled || d.Status == "fired" || d.Status == "out" {
		return true
	}
	if d.Status == "active" || d.Status == "" {
		return false
	}
	return (d.From == "" || d.From <= end.In(c.location()).Format(time.DateOnly)) && (d.Until == "" || d.Until >= now.In(c.location()).Format(time.DateOnly))
}

func (d *Member) availableDays(now time.Time, c ReviewPolicy) (int, int) {
	days, week := 30, 7
	holidays := c.holidays()
	local := now.In(c.location())
	for i := 0; i < 30; i++ {
		day := local.AddDate(0, 0, -i)
		absent := func(off Absence) bool { return !day.Before(off.From) && day.Before(off.To) }
		if !c.worksOn(day, holidays) || d.Disabled && (d.DisabledFrom.IsZero() || !day.Before(d.DisabledFrom)) ||
			slices.ContainsFunc(d.Periods, absent) || slices.ContainsFunc(d.DisabledPeriods, absent) {
			days--
			if i < 7 {
				week--
			}
		}
	}
	return days, week
}

type Workload struct {
	Saved, AccessMissing bool
	Profile
	Active, Week, Month, Late, Remaining, Days, WeekDays, Count, Violations int
	Load, Limit, CompletedUnits, WeekUnits                                  float64
	Connection                                                              string
	Available                                                               bool
	Skills                                                                  []string
}

// Convert completed work to daily shares of each individual limit. Recent
// activity is included separately so one busy week is not hidden by a quiet month.
func (w *Workload) recentLoad() float64 {
	daily := func(count int, units float64, days int) float64 {
		return (float64(count)/float64(w.Count) + units/w.Limit) / (2 * float64(max(1, days)))
	}
	return .65*daily(w.Month, w.CompletedUnits, w.Days) + .35*daily(w.Week, w.WeekUnits, w.WeekDays)
}

type Size struct {
	Points                               int
	TotalFiles, TotalAdded, TotalDeleted int
	Label                                string
	Units                                float64
	Files, Added, Deleted                int
	Languages, Modules                   []string
}

func language(file string) string {
	ext := strings.ToLower(path.Ext(file))
	if v := map[string]string{".go": "Go", ".ts": "TypeScript", ".tsx": "TypeScript/React", ".jsx": "JavaScript/React", ".js": "JavaScript", ".py": "Python", ".rb": "Ruby", ".rs": "Rust", ".kt": "Kotlin", ".java": "Java", ".cpp": "C++", ".cs": "C#", ".sql": "SQL", ".css": "CSS", ".html": "HTML", ".swift": "Swift", ".php": "PHP", ".vue": "Vue", ".md": "Markdown", ".yml": "YAML", ".yaml": "YAML"}[ext]; v != "" {
		return v
	}
	if ext == "" {
		return path.Base(file)
	}
	return ext
}
func ignored(f domain.PullFile) bool {
	n := strings.ToLower(path.Base(f.Path))
	return f.Excluded || strings.HasSuffix(n, ".lock") || strings.HasSuffix(n, ".min.js") || strings.HasSuffix(n, ".pb.go") || strings.Contains(n, ".generated.") || n == "package-lock.json" || n == "pnpm-lock.yaml" || n == "go.sum"
}
func (c ReviewPolicy) size(p *domain.Pull) Size {
	s := Size{}
	langs, dirs := map[string]bool{}, map[string]bool{}
	points := 0
	factors := c.Factors
	if len(factors) != 3 {
		factors = defaultPolicy().Factors
	}
	for _, f := range p.Changes {
		s.TotalFiles++
		s.TotalAdded += max(0, f.Additions)
		s.TotalDeleted += max(0, f.Deletions)
		if ignored(f) {
			continue
		}
		s.Files++
		s.Added += max(0, f.Additions)
		s.Deleted += max(0, f.Deletions)
		l, d := language(f.Path), path.Dir(f.Path)
		if !langs[l] {
			s.Languages = append(s.Languages, l)
			langs[l] = true
		}
		if !dirs[d] {
			s.Modules = append(s.Modules, d)
			dirs[d] = true
		}
		if l == "SQL" || strings.Contains(f.Path, "migration") {
			points += factors[2]
		}
	}
	points += s.Added + s.Deleted + factors[0]*s.Files + factors[1]*max(0, len(dirs)-1)
	s.Points = points
	i := 0
	for i < 4 && points > c.Sizes[i] {
		i++
	}
	s.Label = []string{"XS", "S", "M", "L", "XL"}[i]
	s.Units = c.Units[i]
	if !p.FilesOK {
		s.Label = "?"
		s.Units = c.Units[4]
	}
	return s
}

type Choice struct {
	recent                        float64
	Login, Reason                 string
	Skill, Score, After, Relative float64
	Files, Modules, Reviews       int
	Full, Previous, PreviewOnly   bool
	Parts                         [6]float64
}

func (f *flowBoard) rank(row *FlowRow, end time.Time) []Choice {
	p, s, c := row.pr, row.Size, f.Policy
	list := make([]Choice, 0, len(f.People))
	for k, w := range f.People {
		d := f.state.Members[k]
		x := Choice{Login: k, After: w.Load + s.Units, Previous: k == row.Previous}
		unitRatio, countRatio := x.After/w.Limit, float64(w.Active+1)/float64(w.Count)
		x.Relative = (unitRatio + countRatio) / 2
		h := p.History[k]
		if h == nil {
			h = &domain.Experience{}
		}
		x.Files = min(s.Files, h.Files)
		dir := p.DirectoryHistory[k]
		x.Modules = dir.Modules
		related := min(s.Files-x.Files, max(h.Modules, dir.Files))
		if x.Modules == 0 && h.Modules > 0 {
			x.Modules = min(h.Modules, len(s.Modules))
		}
		seen := map[int]bool{}
		for _, dir := range s.Modules {
			for iid, t := range f.index.modules[dir][k] {
				if iid != p.IID && t.Before(f.now) {
					seen[iid] = true
				}
			}
		}
		x.Reviews = len(seen)
		experience := p.Stack[k]
		matches := 0
		for _, l := range s.Languages {
			if experience[l] > 0 {
				matches++
			}
		}
		last := h.Last
		if dir.Last.After(last) {
			last = dir.Last
		}
		freshness := math.Exp2(-max(0, f.now.Sub(last).Hours()) / 24 / float64(max(1, f.halfLife)))
		coverage := min(1, (float64(x.Files)+.5*float64(related))/float64(max(1, s.Files)))
		recent := w.recentLoad()
		if c.Weights[5] > 0 {
			x.recent = recent
		}
		x.Parts = [6]float64{
			coverage * (.6 + .4*freshness),
			float64(matches) / float64(max(1, len(s.Languages))),
			1 - math.Exp(-float64(experience[""])/10),
			1 - math.Exp(-float64(x.Reviews)/3),
			max(0, 1-x.Relative),
			1 / (1 + recent),
		}
		total := 0.
		for i, v := range c.Weights {
			total += v
			x.Score += v * x.Parts[i]
			if i == 3 {
				x.Skill = min(100, 100*x.Score/total)
			}
		}
		x.Score = min(100, 100*x.Score/total)
		if c.Penalize {
			x.Score /= 1 + .25*float64(w.Violations)
		}
		// Missing collaborator data permits a workload preview only. An
		// authoritative list excluding the account still rules it out.
		x.PreviewOnly = f.github && (!f.Publish || f.meta.Access == nil)
		switch {
		case row.Confirming || f.state.confirming(k):
			x.Reason = "Ожидается сверка назначения с GitHub"
		case !eligible(p, k):
			x.Reason = "Автор PR"
		case slices.Contains(row.assigned, k):
			x.Reason = "Уже назначен"
		case metrics.IsBot(domain.Author{Login: k, Name: w.Name}) || f.meta.Blocked[k]:
			x.Reason = "Сервисный аккаунт"
		case d != nil && d.unavailable(f.now, end, c):
			x.Reason = "Недоступен в срок проверки"
		case f.github && f.meta.Access != nil && (f.meta.Access[k] == 0 || d != nil && d.GitID != 0 && d.GitID != f.meta.Access[k]):
			x.Reason = "Не подтверждён доступ GitHub"
		case c.ExcludeLate && w.Violations > 0:
			x.Reason = "Есть просрочки"
		case !p.FilesOK || !p.EventsOK || p.MissingCommits || s.Files == 0 || coverage == 0 && matches == 0 && x.Reviews == 0:
			x.Reason = "Недостаточно данных о компетенциях"
		case x.Skill < float64(c.Minimum):
			x.Reason = "Ниже порога компетенций"
		case unitRatio > 1 || countRatio > 1:
			x.Full = true
			x.Reason = "Превышение лимита"
		}
		list = append(list, x)
	}
	balance(list, float64(c.Gap))
	return list
}

// Form non-overlapping bands to avoid a non-transitive pairwise sort.
func balance(list []Choice, gap float64) {
	slices.SortFunc(list, func(a, b Choice) int {
		if (a.Reason == "") != (b.Reason == "") {
			if a.Reason == "" {
				return -1
			}
			return 1
		}
		if a.Previous != b.Previous {
			if a.Previous {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Skill, a.Skill)
	})
	for i := 0; i < len(list); {
		j := i + 1
		for j < len(list) && list[j].Previous == list[i].Previous && list[j].Reason == list[i].Reason && list[i].Skill-list[j].Skill <= gap {
			j++
		}
		slices.SortFunc(list[i:j], func(a, b Choice) int {
			return cmp.Or(cmp.Compare(a.Relative, b.Relative), cmp.Compare(a.recent, b.recent), cmp.Compare(b.Score, a.Score), strings.Compare(a.Login, b.Login))
		})
		i = j
	}
}
