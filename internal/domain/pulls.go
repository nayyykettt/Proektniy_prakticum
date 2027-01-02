package domain

import "time"

// Pull хранит снимок провайдера и факты графа на дату открытия.
type Pull struct {
	IndexVersion int
	// Directory coverage is separate from the file graph used by the legacy PR report.
	DirectoryHistory map[string]DirectoryExperience
	Stack            map[string]map[string]int
	HeadSHA, BaseSHA string
	Fetched          time.Time
	MergeRequest
	URL, Body, Source, Target string
	Updated                   time.Time
	MissingCommits            bool
	Draft, FilesOK, EventsOK  bool
	Remote, RemoteTeams       []string
	Events                    []ReviewEvent
	Changes                   []PullFile
	CommitsSHA                []string
	ExcludedAuthors           []string
	History                   map[string]*Experience
}

type PullFile struct {
	FileChange
	People map[string]*FileHistory
}

type FileHistory struct {
	Count int
	Last  time.Time
}

type ReviewEvent struct {
	Path                string `json:",omitempty"`
	EventKey            string `json:",omitempty"`
	ActorID             int64  `json:",omitempty"`
	Submitted           bool
	PreviousResult      string
	Kind, Actor, Target string
	URL, Commit         string
	ReviewID            int64
	At                  time.Time
}

type DirectoryExperience struct {
	Modules, Files int
	Last           time.Time
}

type Experience struct {
	Files, Commits, Days, Lines, Modules int
	Last                                 time.Time
}

type Assignment struct {
	Operation     string `json:",omitempty"`
	IID           int
	Actor         string
	At            time.Time
	Before, After []string
	Mode          string
}

type ReviewConfig struct {
	Hours              [3]int
	Overload, HalfLife int
	Weights            [5]float64
}

func DefaultReviewConfig() ReviewConfig {
	return ReviewConfig{[3]int{4, 12, 24}, 4, 90, [5]float64{40, 20, 15, 15, 10}}
}

type PullCache struct {
	GitHubIssuesSyncedAt time.Time
	ReviewEventVersion   int
	IndexedSHA           string
	Updated              time.Time
	Warning              string
	Accounts             map[string]string // подтверждённые связи email с логином
	Blocked              map[string]bool
	GitHub               bool
	Access               map[string]int64
	AccessAt             time.Time
	LastAttempt, RetryAt time.Time
	Authenticated        bool
	AccessError          string
}
