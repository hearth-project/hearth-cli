package client

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// `hearth setup` runs through an ordered sequence of stages (login, machine
// naming, workspace selection, library/restore, MCP registration, daemon start,
// SSH setup, macOS app install, bundled skills, ready). A failure, Ctrl-C, or
// dropped network can stop setup midway.
//
// <home>/setup.json records per-stage progress (status, timestamp, note/error)
// and whether setup reached ready. It holds no secrets (no token, password, or
// vault key). Missing, partial, corrupt, or future-version files are tolerated
// gracefully so setup, status, and onboard status never fail because of it.

const (
	// SetupStateFile is the persisted setup progress marker inside <home>.
	SetupStateFile = "setup.json"

	setupStateVersion = 1

	// SetupStatusDone marks a stage that completed cleanly.
	SetupStatusDone = "done"
	// SetupStatusFailed marks a stage that failed and stopped setup.
	SetupStatusFailed = "failed"
)

// Ordered setup stage names matching `hearth setup`.
const (
	SetupStageLogin     = "login"
	SetupStageNamed     = "named"
	SetupStageWorkspace = "workspace"
	SetupStageLibrary   = "library"
	SetupStageMCP       = "mcp"
	SetupStageDaemon    = "daemon"
	SetupStageSSH       = "ssh"
	SetupStageApp       = "app"
	SetupStageSkills    = "skills"
	SetupStageReady     = "ready"
)

// SetupStageOrder defines the canonical execution order of setup stages.
var SetupStageOrder = []string{
	SetupStageLogin,
	SetupStageNamed,
	SetupStageWorkspace,
	SetupStageLibrary,
	SetupStageMCP,
	SetupStageDaemon,
	SetupStageSSH,
	SetupStageApp,
	SetupStageSkills,
	SetupStageReady,
}

// SetupStageState records the outcome of one setup stage.
type SetupStageState struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	UpdatedAt int64  `json:"updated_at"`
	Note      string `json:"note,omitempty"`
	Error     string `json:"error,omitempty"`
}

// SetupState is the persisted progress marker in <home>/setup.json.
type SetupState struct {
	Version     int               `json:"version"`
	Server      string            `json:"server,omitempty"`
	Email       string            `json:"email,omitempty"`
	DeviceID    string            `json:"device_id,omitempty"`
	Home        string            `json:"home,omitempty"`
	Workspace   string            `json:"workspace,omitempty"`
	StartedAt   int64             `json:"started_at,omitempty"`
	UpdatedAt   int64             `json:"updated_at,omitempty"`
	CompletedAt int64             `json:"completed_at,omitempty"`
	Ready       bool              `json:"ready"`
	LastStage   string            `json:"last_stage,omitempty"`
	FailedStage string            `json:"failed_stage,omitempty"`
	LastError   string            `json:"last_error,omitempty"`
	Stages      []SetupStageState `json:"stages,omitempty"`
}

// SetupStatePath returns the path to <home>/setup.json.
func SetupStatePath(home string) string { return filepath.Join(home, SetupStateFile) }

// LoadSetupState reads <home>/setup.json. It returns nil when the file is
// missing, unreadable, empty, corrupt, or written by a newer client version.
func LoadSetupState(home string) *SetupState {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	var s SetupState
	if err := loadJSON(SetupStatePath(home), &s); err != nil {
		return nil
	}
	if s.Version > setupStateVersion {
		return nil
	}
	// Treat a completely empty JSON object ("{}") as absent rather than a bogus
	// incomplete setup.
	if s.Version == 0 && !s.Ready && s.CompletedAt == 0 && s.StartedAt == 0 &&
		len(s.Stages) == 0 && s.FailedStage == "" && s.LastStage == "" &&
		s.LastError == "" && s.Server == "" && s.Email == "" {
		return nil
	}
	if s.Version <= 0 {
		s.Version = setupStateVersion
	}
	return &s
}

// SaveSetupState atomically writes <home>/setup.json with 0600 permissions.
func SaveSetupState(home string, s *SetupState) error {
	if s == nil {
		return errors.New("nil setup state")
	}
	if strings.TrimSpace(home) == "" {
		return errors.New("empty hearth home")
	}
	now := time.Now().Unix()
	s.Version = setupStateVersion
	s.Server = strings.TrimRight(strings.TrimSpace(s.Server), "/")
	if s.StartedAt == 0 {
		s.StartedAt = now
	}
	s.UpdatedAt = now
	b, err := jsonIndent(s)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(SetupStatePath(home), b, 0o600)
}

// Stage returns the recorded state for name, if present.
func (s *SetupState) Stage(name string) (SetupStageState, bool) {
	if s == nil {
		return SetupStageState{}, false
	}
	for _, st := range s.Stages {
		if st.Name == name {
			return st, true
		}
	}
	return SetupStageState{}, false
}

// Done reports whether stage completed cleanly.
func (s *SetupState) Done(stage string) bool {
	st, ok := s.Stage(stage)
	return ok && st.Status == SetupStatusDone
}

// IsComplete reports whether setup finished and reached ready.
func (s *SetupState) IsComplete() bool {
	if s == nil || s.FailedStage != "" {
		return false
	}
	return s.Ready || s.CompletedAt > 0 || s.Done(SetupStageReady)
}

// Incomplete reports whether a persisted setup state exists and did not finish.
func (s *SetupState) Incomplete() bool {
	return s != nil && !s.IsComplete()
}

// LastCompletedStage returns the furthest completed stage in canonical order,
// or "" if none completed.
func (s *SetupState) LastCompletedStage() string {
	if s == nil {
		return ""
	}
	last := ""
	for _, name := range SetupStageOrder {
		if s.Done(name) {
			last = name
		}
	}
	if last != "" {
		return last
	}
	for _, st := range s.Stages {
		if st.Status == SetupStatusDone && st.Name != "" {
			last = st.Name
		}
	}
	return last
}

// ResumeStage returns the stage from which an incomplete setup should resume.
// It returns "" when setup is complete or nil.
func (s *SetupState) ResumeStage() string {
	if s == nil || s.IsComplete() {
		return ""
	}
	if s.FailedStage != "" && !s.Done(s.FailedStage) {
		return s.FailedStage
	}
	for _, name := range SetupStageOrder {
		if !s.Done(name) {
			return name
		}
	}
	return SetupStageReady
}

// Matches reports whether this setup state belongs to the given server and email.
func (s *SetupState) Matches(server, email string) bool {
	if s == nil {
		return false
	}
	srv := strings.TrimRight(strings.TrimSpace(server), "/")
	if s.Server != "" && srv != "" && strings.TrimRight(s.Server, "/") != srv {
		return false
	}
	if s.Email != "" && email != "" && !strings.EqualFold(s.Email, email) {
		return false
	}
	return s.Server != "" || s.Email != "" || len(s.Stages) > 0 || s.FailedStage != ""
}

func stageOrderIndex(name string) int {
	if i := slices.Index(SetupStageOrder, name); i >= 0 {
		return i
	}
	return len(SetupStageOrder)
}

func (s *SetupState) upsertStage(st SetupStageState) {
	for i := range s.Stages {
		if s.Stages[i].Name == st.Name {
			s.Stages[i] = st
			return
		}
	}
	s.Stages = append(s.Stages, st)
	slices.SortStableFunc(s.Stages, func(a, b SetupStageState) int {
		return stageOrderIndex(a.Name) - stageOrderIndex(b.Name)
	})
}

// MarkDone records stage as done and atomically persists <home>/setup.json.
func (s *SetupState) MarkDone(home, stage, note string) error {
	if s == nil {
		return errors.New("nil setup state")
	}
	now := time.Now().Unix()
	s.upsertStage(SetupStageState{
		Name:      stage,
		Status:    SetupStatusDone,
		UpdatedAt: now,
		Note:      strings.TrimSpace(note),
	})
	s.LastStage = stage
	if s.FailedStage == stage {
		s.FailedStage = ""
		s.LastError = ""
	}
	if stage == SetupStageReady {
		s.Ready = true
		s.CompletedAt = now
		s.FailedStage = ""
		s.LastError = ""
	}
	return SaveSetupState(home, s)
}

// MarkFailed records stage as failed with err and atomically persists <home>/setup.json.
func (s *SetupState) MarkFailed(home, stage string, err error) error {
	if s == nil {
		return errors.New("nil setup state")
	}
	msg := ""
	if err != nil {
		msg = strings.TrimSpace(err.Error())
	}
	now := time.Now().Unix()
	s.Stages = slices.DeleteFunc(s.Stages, func(st SetupStageState) bool {
		return st.Name == SetupStageReady
	})
	s.upsertStage(SetupStageState{
		Name:      stage,
		Status:    SetupStatusFailed,
		UpdatedAt: now,
		Error:     msg,
	})
	s.Ready = false
	s.CompletedAt = 0
	s.FailedStage = stage
	s.LastError = msg
	return SaveSetupState(home, s)
}

// MarkReady marks setup as completed/ready and persists <home>/setup.json.
func (s *SetupState) MarkReady(home, note string) error {
	return s.MarkDone(home, SetupStageReady, note)
}

// rehomeSetupState updates home and workspace inside <home>/setup.json after a
// workspace move, if a setup.json file is present.
func rehomeSetupState(home, ws string) {
	s := LoadSetupState(home)
	if s == nil {
		return
	}
	s.Home = home
	s.Workspace = ws
	_ = SaveSetupState(home, s)
}
