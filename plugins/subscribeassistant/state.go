package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const stateFileName = "state.json"

type PendingSource struct {
	Reason    string  `json:"reason,omitempty"`
	Since     float64 `json:"since,omitempty"`
	UpdatedAt float64 `json:"updated_at,omitempty"`
}

type DownloadPendingItem struct {
	Hash        string  `json:"hash,omitempty"`
	StartedAt   float64 `json:"started_at,omitempty"`
	Episodes    []int   `json:"episodes,omitempty"`
	Downloader  string  `json:"downloader,omitempty"`
	Enclosure   string  `json:"enclosure,omitempty"`
	PageURL     string  `json:"page_url,omitempty"`
	Title       string  `json:"title,omitempty"`
	Description string  `json:"description,omitempty"`
}

type TimeoutScopeState struct {
	FailCount       int     `json:"fail_count"`
	WindowStart     float64 `json:"window_start,omitempty"`
	LastFailTime    float64 `json:"last_fail_time,omitempty"`
	LastTorrentHash string  `json:"last_torrent_hash,omitempty"`
	IgnoreUntil     float64 `json:"ignore_until,omitempty"`
}

type PriorityBaseline struct {
	EpisodePriority map[string]int `json:"episode_priority_baseline,omitempty"`
	Contributed     int            `json:"contributed_priority,omitempty"`
	CurrentPriority int            `json:"current_priority_baseline,omitempty"`
}

type SubscribeTask struct {
	PendingSources    map[string]PendingSource       `json:"pending_sources,omitempty"`
	State             string                         `json:"state,omitempty"`
	Source            string                         `json:"source,omitempty"`
	Reason            string                         `json:"reason,omitempty"`
	Since             float64                        `json:"since,omitempty"`
	ExitAt            float64                        `json:"exit_at,omitempty"`
	ExitReason        string                         `json:"exit_reason,omitempty"`
	DownloadPending   map[string]DownloadPendingItem `json:"download_pending,omitempty"`
	PauseReason       string                         `json:"pause_reason,omitempty"`
	PauseSince        float64                        `json:"pause_since,omitempty"`
	PauseDetail       string                         `json:"pause_detail,omitempty"`
	ProbeScheduledAt  float64                        `json:"paused_probe_scheduled_run_at,omitempty"`
	ProbeReason       string                         `json:"paused_probe_reason,omitempty"`
	ProbeLastAt       float64                        `json:"paused_probe_last_scheduled_at,omitempty"`
	ResumeGuardReason string                         `json:"paused_probe_resume_guard_reason,omitempty"`
	ResumeGuardUntil  float64                        `json:"paused_probe_resume_guard_until,omitempty"`
	TimeoutStates     map[string]TimeoutScopeState   `json:"timeout_states,omitempty"`
	BestVersionAnchor float64                        `json:"best_version_anchor,omitempty"`
	BackfillAt        float64                        `json:"backfill_at,omitempty"`
	PriorityBaselines map[string]PriorityBaseline    `json:"priority_baselines,omitempty"`
}

type TorrentTask struct {
	Hash             string  `json:"hash"`
	SubscribeID      int64   `json:"subscribe_id,omitempty"`
	Episodes         []int   `json:"episodes,omitempty"`
	Downloader       string  `json:"downloader,omitempty"`
	Enclosure        string  `json:"enclosure,omitempty"`
	PageURL          string  `json:"page_url,omitempty"`
	Title            string  `json:"title,omitempty"`
	Description      string  `json:"description,omitempty"`
	Site             string  `json:"site,omitempty"`
	SiteName         string  `json:"site_name,omitempty"`
	BaselineProgress float64 `json:"baseline_progress"`
	BaselineAt       float64 `json:"baseline_at"`
	QueueGrace       float64 `json:"queue_grace_seconds"`
	LastTimeoutCheck float64 `json:"last_timeout_check_at,omitempty"`
	RetryCount       int     `json:"retry_count,omitempty"`
	ManualReview     int     `json:"manual_review_count,omitempty"`
	MissingCount     int     `json:"missing_count,omitempty"`
	Time             float64 `json:"time,omitempty"`
	AddedOn          int64   `json:"added_on,omitempty"`
	DeleteRequested  bool    `json:"delete_requested,omitempty"`
}

type BlockRecord struct {
	BlockedAt       float64  `json:"blocked_at"`
	Reason          string   `json:"reason,omitempty"`
	ObservationKind string   `json:"observation_kind,omitempty"`
	Signals         []string `json:"signals,omitempty"`
	Confidence      string   `json:"confidence,omitempty"`
	TotalEpisode    int      `json:"total_episode,omitempty"`
	IdentityKey     string   `json:"identity_key,omitempty"`
}

type ReleaseToken struct {
	Signals      []string `json:"signals,omitempty"`
	Confidence   string   `json:"confidence,omitempty"`
	TotalEpisode int      `json:"total_episode,omitempty"`
	ReleasedAt   float64  `json:"released_at,omitempty"`
	IdentityKey  string   `json:"identity_key,omitempty"`
}

type CompletionSnapshot struct {
	MediaSource       string         `json:"media_source,omitempty"`
	MediaID           string         `json:"media_id,omitempty"`
	Season            int            `json:"season"`
	EpisodeGroupID    string         `json:"episode_group_id,omitempty"`
	ScopeSource       string         `json:"scope_source,omitempty"`
	TotalAtCompletion int            `json:"total_at_completion"`
	CompletedAt       float64        `json:"completed_at"`
	SubscribeConfig   map[string]any `json:"subscribe_config,omitempty"`
	SubscribeImage    string         `json:"subscribe_image,omitempty"`
}

type DeletedResource struct {
	Hash               string   `json:"hash,omitempty"`
	SubscribeID        int64    `json:"subscribe_id,omitempty"`
	Episodes           []int    `json:"episodes,omitempty"`
	Downloader         string   `json:"downloader,omitempty"`
	Enclosure          string   `json:"enclosure,omitempty"`
	Enclosures         []string `json:"enclosures,omitempty"`
	PageURL            string   `json:"page_url,omitempty"`
	PageURLs           []string `json:"page_urls,omitempty"`
	Title              string   `json:"title,omitempty"`
	Description        string   `json:"description,omitempty"`
	Site               string   `json:"site,omitempty"`
	SiteName           string   `json:"site_name,omitempty"`
	ResourceIdentities []string `json:"resource_identities,omitempty"`
	DeleteTime         float64  `json:"delete_time,omitempty"`
	DeleteType         string   `json:"delete_type,omitempty"`
}

type VolatilitySample struct {
	Total int     `json:"total"`
	TS    float64 `json:"ts"`
}

type VolatilityEntry struct {
	IdentityKey   string             `json:"identity_key,omitempty"`
	Records       []VolatilitySample `json:"records,omitempty"`
	LastTotal     int                `json:"last_total,omitempty"`
	LastChangedAt float64            `json:"last_total_changed_at,omitempty"`
	UnstableUntil float64            `json:"unstable_until,omitempty"`
	BeforeChange  int                `json:"last_total_before_change,omitempty"`
	AfterChange   int                `json:"last_total_after_change,omitempty"`
	Direction     string             `json:"last_total_change_direction,omitempty"`
}

type SiteEvidence struct {
	Kind               string   `json:"kind"`
	Confidence         string   `json:"confidence,omitempty"`
	MediaSource        string   `json:"media_source,omitempty"`
	MediaID            string   `json:"media_id,omitempty"`
	Season             *int     `json:"season,omitempty"`
	EpisodeGroup       string   `json:"episode_group,omitempty"`
	Type               string   `json:"type,omitempty"`
	SiteCandidateTotal int      `json:"site_candidate_total,omitempty"`
	MaxEpisode         int      `json:"max_episode,omitempty"`
	SiteTotal          int      `json:"site_total,omitempty"`
	CompleteHint       bool     `json:"complete_hint,omitempty"`
	CurrentTargetTotal int      `json:"current_target_total,omitempty"`
	MatchLevel         string   `json:"match_level,omitempty"`
	Source             string   `json:"source,omitempty"`
	SampleTitles       []string `json:"sample_titles,omitempty"`
	ScannedAt          float64  `json:"scanned_at,omitempty"`
	ExpiresAt          float64  `json:"expires_at,omitempty"`
	Reason             string   `json:"reason,omitempty"`
}

type SiteEvidenceRow struct {
	IdentityKey   string        `json:"identity_key,omitempty"`
	Snapshot      *SiteEvidence `json:"snapshot,omitempty"`
	AppliedTotal  int           `json:"applied_total,omitempty"`
	AppliedAt     float64       `json:"applied_at,omitempty"`
	AppliedReason string        `json:"applied_reason,omitempty"`
}

type StoragePathRef struct {
	Storage string `json:"storage,omitempty"`
	Path    string `json:"path,omitempty"`
}

type CleanupTask struct {
	MediaSource string           `json:"media_source,omitempty"`
	MediaID     string           `json:"media_id,omitempty"`
	TMDBID      int              `json:"tmdbid,omitempty"`
	Scene       string           `json:"scene,omitempty"`
	Title       string           `json:"title,omitempty"`
	Type        string           `json:"type,omitempty"`
	Season      string           `json:"season,omitempty"`
	Episodes    []int            `json:"episodes,omitempty"`
	DestFiles   []StoragePathRef `json:"dest_files,omitempty"`
	CreatedAt   float64          `json:"created_at,omitempty"`
	ExpiresAt   float64          `json:"expires_at,omitempty"`
}

type RecognitionAuditItem struct {
	CandidateID string `json:"candidate_id,omitempty"`
	Title       string `json:"title,omitempty"`
	Action      string `json:"action,omitempty"`
	Code        string `json:"code,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Episodes    []int  `json:"episodes,omitempty"`
}

type RecognitionAuditRecord struct {
	Time        float64                `json:"time"`
	SubscribeID int64                  `json:"subscribe_id,omitempty"`
	Name        string                 `json:"name,omitempty"`
	Mode        string                 `json:"mode,omitempty"`
	Summary     string                 `json:"summary,omitempty"`
	Items       []RecognitionAuditItem `json:"items,omitempty"`
}

type State struct {
	mu                      sync.Mutex                  `json:"-"`
	Subscribes              map[string]*SubscribeTask   `json:"subscribes"`
	Torrents                map[string]*TorrentTask     `json:"torrents"`
	Blocks                  map[string]*BlockRecord     `json:"blocks"`
	Releases                map[string]*ReleaseToken    `json:"releases"`
	Snapshots               []*CompletionSnapshot       `json:"snapshots"`
	Deletes                 map[string]*DeletedResource `json:"deletes"`
	Volatility              map[string]*VolatilityEntry `json:"volatility"`
	SiteEvidence            map[string]*SiteEvidenceRow `json:"site_evidence"`
	CleanupHistories        map[string]*CleanupTask     `json:"subscription_cleanup_histories"`
	RecognitionAudits       []RecognitionAuditRecord    `json:"recognition_audits,omitempty"`
	LastRecognitionNotifyAt map[string]float64          `json:"last_recognition_notify_at,omitempty"`
}

func newState() *State {
	s := &State{}
	s.normalize()
	return s
}

func (s *State) normalize() {
	if s.Subscribes == nil {
		s.Subscribes = map[string]*SubscribeTask{}
	}
	if s.Torrents == nil {
		s.Torrents = map[string]*TorrentTask{}
	}
	if s.Blocks == nil {
		s.Blocks = map[string]*BlockRecord{}
	}
	if s.Releases == nil {
		s.Releases = map[string]*ReleaseToken{}
	}
	if s.Deletes == nil {
		s.Deletes = map[string]*DeletedResource{}
	}
	if s.Volatility == nil {
		s.Volatility = map[string]*VolatilityEntry{}
	}
	if s.SiteEvidence == nil {
		s.SiteEvidence = map[string]*SiteEvidenceRow{}
	}
	if s.CleanupHistories == nil {
		s.CleanupHistories = map[string]*CleanupTask{}
	}
	if s.LastRecognitionNotifyAt == nil {
		s.LastRecognitionNotifyAt = map[string]float64{}
	}
	if s.Snapshots == nil {
		s.Snapshots = []*CompletionSnapshot{}
	}
}

func loadState(dir string) (*State, error) {
	st := newState()
	if dir == "" {
		return st, nil
	}
	b, err := os.ReadFile(filepath.Join(dir, stateFileName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return nil, err
	}
	if len(b) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("解析插件状态失败: %w", err)
	}
	st.normalize()
	return st, nil
}

func (s *State) save(dir string) error {
	if s == nil {
		return nil
	}
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, stateFileName+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, stateFileName))
}

func (p *Plugin) updateState(fn func(*State)) {
	dir := p.pluginDataDir()
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	if p.state == nil {
		p.state = newState()
	}
	fn(p.state)
	if err := p.state.save(dir); err != nil {
		logWarn("保存订阅助手状态失败", map[string]any{"error": err.Error()})
	}
}

func (p *Plugin) readState(fn func(*State)) {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	if p.state == nil {
		p.state = newState()
	}
	fn(p.state)
}

func nowFloat() float64 { return float64(time.Now().UnixNano()) / 1e9 }
