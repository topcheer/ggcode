package cron

import (
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/restart"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/util"
	runtimedebug "runtime/debug"
)

type Job struct {
	ID          string
	CronExpr    string
	Prompt      string
	Recurring   bool
	QueueIfBusy bool
	CreatedAt   time.Time
	NextFire    time.Time
	Paused      bool
	// Fire outcome bookkeeping (#5657-followup item 6): schedule-face
	// health block - peers see whether a job actually fires.
	LastFire    time.Time `json:"last_fire,omitempty"`
	FireCount   int       `json:"fire_count,omitempty"`
	MissedCount int       `json:"missed_count,omitempty"`
	// Persist marks a non-recurring job as durable across process restarts
	// (persisted with an explicit NextFire and re-adopted on Load while still
	// in the future). Zero-value false keeps ordinary one-shots volatile,
	// preserving the historic session-scoped semantics.
	Persist bool

	// Terminal-state machinery (#5273): consecutive no-diff rounds. When
	// MaxNoDiffRounds > 0 and NoDiffStreak reaches it, a recurring job is
	// auto-paused with PausedReason set (persisted; Resume clears both).
	// Zero defaults keep existing behavior byte-identical.
	NoDiffStreak    int
	MaxNoDiffRounds int
	PausedReason    string
}

func (j *Job) Snapshot() Job {
	return *j
}

type jobJSON struct {
	ID          string `json:"id"`
	CronExpr    string `json:"cron_expr"`
	Prompt      string `json:"prompt"`
	Recurring   bool   `json:"recurring"`
	QueueIfBusy bool   `json:"queue_if_busy"`
	Paused      bool   `json:"paused,omitempty"`
	CreatedAt   string `json:"created_at"`
	// Persist + NextFire are only meaningful for durable one-shot jobs
	// (see Job.Persist); recurring jobs recompute NextFire from CronExpr.
	Persist         bool   `json:"persist,omitempty"`
	NextFire        string `json:"next_fire,omitempty"`
	NoDiffStreak    int    `json:"no_diff_streak,omitempty"`
	MaxNoDiffRounds int    `json:"max_no_diff_rounds,omitempty"`
	PausedReason    string `json:"paused_reason,omitempty"`
}

type sessionStore struct {
	Jobs []jobJSON `json:"jobs"`
}

type Scheduler struct {
	mu     sync.Mutex
	jobs   map[string]*Job
	nextID int
	// enqueue is nil until a frontend installs one (SetEnqueue). The daemon
	// and the desktop host pass a real one to NewScheduler and never park
	// anything; tui2 passes nil and installs it later.
	enqueue func(prompt string, queueIfBusy bool)
	// enqueueMeta, when set, receives the fired job's id and kind next to the
	// prompt so a frontend can attribute the run's result to its job (the tui2
	// unified inbox); fireJob prefers it over enqueue.
	enqueueMeta func(prompt string, queueIfBusy bool, meta EnqueueMeta)
	// pending holds the emissions made while no enqueue was installed (see
	// pendingEmit), in emission order, until SetEnqueue / SetEnqueueMeta flush
	// them. tui2 constructs the scheduler before the shell exists (nil enqueue,
	// installed later by cmd/ggcode's installOpenTUICronEnqueue); a one-shot
	// that fell due while ggcode was down must survive that window instead of
	// being dropped (#6229).
	pending     []pendingEmit
	timers      map[string]*time.Timer
	generations map[string]uint64
	lastEnqueue map[string]time.Time
	storePath   string
	knownIDs    map[string]bool

	patrolInterval time.Duration
	patrolStop     chan struct{}
}

const defaultPatrolInterval = 30 * time.Second

const patrolGrace = 2 * time.Second

// NewScheduler accepts a nil enqueue: the frontend that has nothing to deliver
// to yet (tui2, before its shell exists) keeps it nil so deliver parks the
// scheduler's emissions until SetEnqueue / SetEnqueueMeta install one, instead
// of silently dropping them (#6229).
func NewScheduler(enqueue func(prompt string, queueIfBusy bool), storePath string) *Scheduler {
	s := &Scheduler{
		nextID:      0,
		jobs:        make(map[string]*Job),
		knownIDs:    make(map[string]bool),
		enqueue:     enqueue,
		timers:      make(map[string]*time.Timer),
		generations: make(map[string]uint64),
		lastEnqueue: make(map[string]time.Time),
		storePath:   storePath,
	}
	s.startPatrol()
	return s
}

func (s *Scheduler) startPatrol() {
	s.mu.Lock()
	if s.patrolStop != nil {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.patrolStop = stop
	interval := s.patrolInterval
	s.mu.Unlock()
	if interval <= 0 {
		interval = defaultPatrolInterval
	}

	go safego.Run("cron.scheduler.patrol", func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.patrolCheck()
			}
		}
	})
}

func (s *Scheduler) patrolCheck() {
	now := time.Now()
	removedBroken := false

	s.mu.Lock()

	for id, job := range s.jobs {
		if job.Paused || job.NextFire.IsZero() {
			continue
		}
		if !now.After(job.NextFire.Add(patrolGrace)) {
			continue
		}

		if t, ok := s.timers[id]; ok {
			t.Stop()
			delete(s.timers, id)
		}
		s.generations[id]++

		if job.Recurring {
			next, err := NextTime(job.CronExpr, now)
			if err != nil {
				delete(s.jobs, id)
				removedBroken = true
				debug.Log("cron", "patrol: removed broken cron job %s (invalid expression: %s)", id, job.CronExpr)
				continue
			}
			debug.Log("cron", "patrol: missed fire detected for %s, rescheduled to %s", id, next.Format(time.RFC3339))
			job.MissedCount++
			job.NextFire = next
			s.scheduleJobLocked(job)
		} else {
			debug.Log("cron", "patrol: missed one-shot fire for %s, firing now", id)
			job.MissedCount++
			job.NextFire = now
			s.scheduleJobLocked(job)
		}
	}

	s.mu.Unlock()

	if removedBroken {
		if err := s.save(); err != nil {
			debug.Log("cron", "patrol: failed to persist removal of broken job: %v", err)
		}
	}
}

func (s *Scheduler) Load() {
	if s.storePath == "" {
		return
	}

	data, err := os.ReadFile(s.storePath)
	if err != nil {
		return
	}

	var ss sessionStore
	if err := json.Unmarshal(data, &ss); err != nil {
		debug.Log("cron", "Load: failed to parse store file %s: %v", s.storePath, err)
		return
	}

	sort.Slice(ss.Jobs, func(i, j int) bool {
		return ss.Jobs[i].CreatedAt < ss.Jobs[j].CreatedAt
	})

	expiredFired := 0
	for _, jj := range ss.Jobs {
		if !jj.Recurring {
			// Ordinary one-shots never persisted: skip silently. Durable
			// one-shots (restart nudges) are adopted while still pending.
			if !jj.Persist {
				continue
			}
			fireAt, err := time.Parse(time.RFC3339, jj.NextFire)
			if err != nil || fireAt.IsZero() {
				debug.Log("cron", "Load: dropped persisted one-shot %s (missing/invalid next_fire)", jj.ID)
				continue
			}
			if !time.Now().Before(fireAt) {
				// The durable one-shot expired while the process was down (e.g. a
				// restart-resume nudge whose 3-minute window elapsed during a long
				// downtime). Its intent ("continue the prior task") is still
				// valid for the session that just resumed, so deliver the prompt
				// once now instead of silently dropping it (#5428). The store
				// rewrite below prunes the entry so it cannot re-fire. Routed through
				// deliver: with no enqueue installed yet (tui2 resumes before its
				// shell exists) the prompt waits for one instead of being lost.
				s.deliver(pendingEmit{prompt: jj.Prompt, queueIfBusy: jj.QueueIfBusy, meta: EnqueueMeta{ID: jj.ID, Recurring: jj.Recurring}, hasMeta: true})
				expiredFired++
				// Mark the ID as known so the merge in save() treats its
				// on-disk entry as intentionally absent and prunes it instead
				// of resurrecting it (knownIDs = "seen, deliberately gone").
				s.mu.Lock()
				s.knownIDs[jj.ID] = true
				s.mu.Unlock()
				debug.Log("cron", "Load: delivered expired persisted one-shot %s (was due %s)", jj.ID, fireAt.Format(time.RFC3339))
				continue
			}
			createdAt, _ := time.Parse(time.RFC3339, jj.CreatedAt)
			s.mu.Lock()
			if _, exists := s.jobs[jj.ID]; exists {
				s.mu.Unlock()
				continue
			}
			s.nextID++
			job := &Job{
				ID:          jj.ID,
				Prompt:      jj.Prompt,
				Recurring:   false,
				QueueIfBusy: jj.QueueIfBusy,
				CreatedAt:   createdAt,
				NextFire:    fireAt,
				Persist:     true,
			}
			s.jobs[job.ID] = job
			s.knownIDs[job.ID] = true
			var n int
			fmt.Sscanf(job.ID, "cron-%d", &n)
			if n > s.nextID {
				s.nextID = n
			}
			s.mu.Unlock()
			s.scheduleJob(job)
			debug.Log("cron", "Load: adopted pending one-shot %s (fires %s)", job.ID, fireAt.Format(time.RFC3339))
			continue
		}

		now := time.Now()
		next, err := NextTime(jj.CronExpr, now)
		if err != nil {
			continue
		}

		createdAt, _ := time.Parse(time.RFC3339, jj.CreatedAt)

		s.mu.Lock()
		if _, exists := s.jobs[jj.ID]; exists {
			s.mu.Unlock()
			continue
		}
		s.nextID++
		job := &Job{
			ID:              jj.ID,
			CronExpr:        jj.CronExpr,
			Prompt:          jj.Prompt,
			Recurring:       jj.Recurring,
			QueueIfBusy:     jj.QueueIfBusy,
			CreatedAt:       createdAt,
			Paused:          jj.Paused,
			NoDiffStreak:    jj.NoDiffStreak,
			MaxNoDiffRounds: jj.MaxNoDiffRounds,
			PausedReason:    jj.PausedReason,
		}
		if !job.Paused {
			job.NextFire = next
		}
		s.jobs[job.ID] = job
		s.knownIDs[job.ID] = true
		var n int
		fmt.Sscanf(job.ID, "cron-%d", &n)
		if n > s.nextID {
			s.nextID = n
		}
		s.mu.Unlock()

		if !job.Paused {
			s.scheduleJob(job)
		}
	}

	loadedCount := 0
	s.mu.Lock()
	loadedCount = len(s.jobs)
	s.mu.Unlock()
	if loadedCount > 0 {
		debug.Log("cron", "Load: restored %d recurring cron jobs from %s", loadedCount, s.storePath)
	}
	if expiredFired > 0 {
		// Rewrite the store without the delivered expired one-shots so a
		// later restart cannot deliver them a second time.
		if err := s.save(); err != nil {
			debug.Log("cron", "Load: delivered %d expired one-shot(s) at resume but failed to prune store: %v", expiredFired, err)
		} else {
			debug.Log("cron", "Load: delivered %d expired one-shot(s) at resume; pruned from store", expiredFired)
		}
	}
}

func (s *Scheduler) save() error {
	if s.storePath == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var unlock func()
	if lock, err := util.FileLock(s.storePath + ".flock"); err == nil {
		unlock = lock
		defer unlock()
	} else {
		debug.Log("cron", "save: cross-process lock unavailable for %s: %v", s.storePath, err)
	}

	jobs := make([]jobJSON, 0)
	for _, j := range s.jobs {
		if !j.Recurring && !j.Persist {
			continue
		}
		nextFire := ""
		if j.Persist && !j.NextFire.IsZero() {
			nextFire = j.NextFire.Format(time.RFC3339)
		}
		jobs = append(jobs, jobJSON{
			ID:              j.ID,
			CronExpr:        j.CronExpr,
			Prompt:          j.Prompt,
			Recurring:       j.Recurring,
			QueueIfBusy:     j.QueueIfBusy,
			Paused:          j.Paused,
			CreatedAt:       j.CreatedAt.Format(time.RFC3339),
			Persist:         j.Persist,
			NextFire:        nextFire,
			NoDiffStreak:    j.NoDiffStreak,
			MaxNoDiffRounds: j.MaxNoDiffRounds,
			PausedReason:    j.PausedReason,
		})
	}

	if data, err := os.ReadFile(s.storePath); err == nil {
		var onDisk sessionStore
		if json.Unmarshal(data, &onDisk) == nil {
			inMemory := make(map[string]bool, len(jobs))
			for _, j := range jobs {
				inMemory[j.ID] = true
			}
			for _, jj := range onDisk.Jobs {
				if (jj.Recurring || jj.Persist) && !inMemory[jj.ID] && !s.knownIDs[jj.ID] {
					jobs = append(jobs, jj)
				}
			}
		}
	}

	if len(jobs) == 0 {
		if err := os.Remove(s.storePath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove cron store %s: %w", s.storePath, err)
		}
		if err := os.Remove(s.storePath + ".flock"); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove cron store lock %s: %w", s.storePath+".flock", err)
		}
		return nil
	}

	ss := sessionStore{Jobs: jobs}
	out, err := json.MarshalIndent(ss, "", "  ")
	if err != nil {
		return fmt.Errorf("encode cron store: %w", err)
	}
	dir := filepath.Dir(s.storePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create cron store dir %s: %w", dir, err)
	}
	if err := util.AtomicWriteFile(s.storePath, out, 0644); err != nil {
		return fmt.Errorf("write cron store %s: %w", s.storePath, err)
	}
	return nil
}

func cronIDSuffix() string {
	var b [4]byte
	if _, err := crand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

const minCronIntervalMinutes = 5

// MaxOneShotHorizon is the maximum distance from creation time at which a
// one-shot (non-recurring) job is allowed to fire. A HH:MM-style reminder
// whose time has already passed today resolves to the same time NEXT YEAR,
// silently postponing the reminder for months; one-shot schedules farther
// out than this horizon are rejected at creation so the mistake surfaces
// immediately. Users who genuinely need a far-future one-shot reminder
// should spell out the full date (month and day) in the schedule.
// Recurring jobs (daily/weekly/...) are never subject to this limit.
const MaxOneShotHorizon = 90 * 24 * time.Hour

// checkOneShotHorizon rejects a one-shot (non-recurring) job whose next
// fire time lies farther than horizon from now. The horizon is a parameter
// (production callers pass MaxOneShotHorizon) so tests can probe the exact
// boundary. Recurring jobs pass unconditionally.
func checkOneShotHorizon(recurring bool, cronExpr string, next, now time.Time, horizon time.Duration) error {
	if recurring || next.IsZero() || horizon <= 0 {
		return nil
	}
	if d := next.Sub(now); d > horizon {
		return fmt.Errorf(
			"one-shot schedule %q would first fire at %s (%s from now, limit %s): "+
				"the intended time has most likely already passed and rolled over to next year; "+
				"if you really want a reminder that far ahead, specify the full date (month and day) explicitly",
			cronExpr, next.Format("2006-01-02 15:04"), d.Round(time.Minute), horizon)
	}
	return nil
}

func (s *Scheduler) Create(cronExpr, prompt string, recurring bool, queueIfBusy bool) (Job, error) {
	return s.CreateAcknowledgedFar(cronExpr, prompt, recurring, queueIfBusy, false)
}

// CreateOneShotAt creates a durable one-shot job firing exactly at fireAt
// (no cron expression; NextFire is authoritative). The job is persisted with
// its explicit NextFire and survives process restarts: on Load, a still-
// pending instance is re-adopted and an expired one is dropped without
// firing. Intended for cross-restart nudges such as the restart tool's
// resume prompt. queueIfBusy should be true so the prompt still enqueues
// while the resumed session is busy.
func (s *Scheduler) CreateOneShotAt(fireAt time.Time, prompt string, queueIfBusy bool) (Job, error) {
	if strings.TrimSpace(prompt) == "" {
		return Job{}, fmt.Errorf("one-shot prompt is required")
	}
	if fireAt.IsZero() {
		return Job{}, fmt.Errorf("one-shot fire time is required")
	}

	now := time.Now()
	s.mu.Lock()
	s.nextID++
	id := fmt.Sprintf("cron-%d-%s", s.nextID, cronIDSuffix())
	job := &Job{
		ID:          id,
		Prompt:      prompt,
		Recurring:   false,
		QueueIfBusy: queueIfBusy,
		CreatedAt:   now,
		NextFire:    fireAt,
		Persist:     true,
	}
	s.jobs[id] = job
	s.knownIDs[id] = true
	// Snapshot under the lock: scheduleJob (below) arms a timer whose fire
	// path mutates job fields concurrently — a post-unlock Snapshot() read
	// raced it (surfaced by the #5753 nudge test under -race).
	snap := job.Snapshot()
	s.mu.Unlock()

	s.scheduleJob(job)
	if err := s.save(); err != nil {
		s.mu.Lock()
		if timer, ok := s.timers[id]; ok {
			timer.Stop()
			delete(s.timers, id)
		}
		delete(s.jobs, id)
		s.mu.Unlock()
		debug.Log("cron", "CreateOneShotAt: failed to persist job %s: %v", id, err)
		return Job{}, err
	}

	debug.Log("cron", "CreateOneShotAt: added durable one-shot %s (fires %s)", id, fireAt.Format(time.RFC3339))
	return snap, nil
}

// restartResumeNudgeID is the stable ID the restart tool arms its durable
// resume nudge under. Because CreateOneShotWithID replaces a still-pending
// job with the same ID instead of adding another one, a double restart
// (restart → resume → restart again before the nudge fires) re-arms a
// single nudge instead of stacking duplicates (#5425).
const RestartResumeNudgeID = "restart-resume-nudge"

// CreateOneShotWithID arms a durable one-shot under a caller-owned stable
// ID with replace semantics: if a pending one-shot with the same ID already
// exists, its fire time (and prompt/queue policy) is updated in place — one
// logical nudge stays one job no matter how many times it is re-armed.
func (s *Scheduler) CreateOneShotWithID(id string, fireAt time.Time, prompt string, queueIfBusy bool) (Job, error) {
	if strings.TrimSpace(prompt) == "" {
		return Job{}, fmt.Errorf("one-shot prompt is required")
	}
	if fireAt.IsZero() {
		return Job{}, fmt.Errorf("one-shot fire time is required")
	}
	if strings.TrimSpace(id) == "" {
		return Job{}, fmt.Errorf("one-shot id is required")
	}

	now := time.Now()
	s.mu.Lock()
	replaced := false
	job, exists := s.jobs[id]
	if exists && job.Recurring {
		s.mu.Unlock()
		return Job{}, fmt.Errorf("id %s is held by a recurring job", id)
	}
	if exists {
		job.NextFire = fireAt
		job.Prompt = prompt
		job.QueueIfBusy = queueIfBusy
		job.Persist = true
		replaced = true
	} else {
		s.nextID++
		job = &Job{
			ID:          id,
			Prompt:      prompt,
			Recurring:   false,
			QueueIfBusy: queueIfBusy,
			CreatedAt:   now,
			NextFire:    fireAt,
			Persist:     true,
		}
		s.jobs[id] = job
		s.knownIDs[id] = true
	}
	snap := job.Snapshot() // under lock; see CreateOneShotAt
	s.mu.Unlock()

	s.scheduleJob(job)
	if err := s.save(); err != nil {
		s.mu.Lock()
		if !replaced {
			if timer, ok := s.timers[id]; ok {
				timer.Stop()
				delete(s.timers, id)
			}
			delete(s.jobs, id)
		}
		s.mu.Unlock()
		debug.Log("cron", "CreateOneShotWithID: failed to persist job %s: %v", id, err)
		return Job{}, err
	}

	if replaced {
		debug.Log("cron", "CreateOneShotWithID: re-armed durable one-shot %s (fires %s)", id, fireAt.Format(time.RFC3339))
	} else {
		debug.Log("cron", "CreateOneShotWithID: added durable one-shot %s (fires %s)", id, fireAt.Format(time.RFC3339))
	}
	return snap, nil
}

// CreateAcknowledgedFar behaves like Create but lets the caller explicitly
// acknowledge a one-shot first fire beyond MaxOneShotHorizon (the far=false
// default rejects it). When acknowledged and the horizon is exceeded, the
// job is still created but a WARNING is logged so the far-future fire is
// visible in diagnostics (the year+1 rollover trap is opt-in, not silent).
func (s *Scheduler) CreateAcknowledgedFar(cronExpr, prompt string, recurring, queueIfBusy, farAcknowledged bool) (Job, error) {
	now := time.Now()
	next, err := NextTime(cronExpr, now)
	if err != nil {
		return Job{}, err
	}

	if err := checkOneShotHorizon(recurring, cronExpr, next, now, MaxOneShotHorizon); err != nil {
		if !farAcknowledged {
			debug.Log("cron", "Create: rejected one-shot job (expr=%s): %v", cronExpr, err)
			return Job{}, err
		}
		debug.Log("cron", "WARNING: one-shot job acknowledged to fire far in the future (expr=%s): %v", cronExpr, err)
	}

	second, _ := NextTime(cronExpr, next)
	interval := second.Sub(next)
	if interval > 0 && interval < time.Duration(minCronIntervalMinutes)*time.Minute {
		return Job{}, fmt.Errorf("cron interval too short: %v (minimum %d minutes). Use a larger interval to avoid flooding the agent with repeated prompts.", interval, minCronIntervalMinutes)
	}

	s.mu.Lock()
	s.nextID++
	id := fmt.Sprintf("cron-%d-%s", s.nextID, cronIDSuffix())
	job := &Job{
		ID:          id,
		CronExpr:    cronExpr,
		Prompt:      prompt,
		Recurring:   recurring,
		QueueIfBusy: queueIfBusy,
		CreatedAt:   now,
		NextFire:    next,
	}
	s.jobs[id] = job
	s.knownIDs[id] = true
	snap := job.Snapshot() // under lock; see CreateOneShotAt
	s.mu.Unlock()

	s.scheduleJob(job)
	if err := s.save(); err != nil {
		s.mu.Lock()
		if timer, ok := s.timers[id]; ok {
			timer.Stop()
			delete(s.timers, id)
		}
		delete(s.jobs, id)
		s.mu.Unlock()
		debug.Log("cron", "Create: failed to persist job %s: %v", id, err)
		return Job{}, err
	}

	debug.Log("cron", "Create: added job %s (expr=%s recurring=%t)", id, cronExpr, recurring)
	return snap, nil
}

func (s *Scheduler) Delete(id string) bool {
	deleted, err := s.DeleteWithError(id)
	return deleted && err == nil
}

func (s *Scheduler) DeleteWithError(id string) (bool, error) {
	s.mu.Lock()
	job, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return false, nil
	}
	timer, hadTimer := s.timers[id]
	if hadTimer {
		timer.Stop()
		delete(s.timers, id)
	}
	delete(s.jobs, id)
	s.mu.Unlock()

	if err := s.save(); err != nil {
		s.mu.Lock()
		s.jobs[id] = job
		if hadTimer {
			s.scheduleJobLocked(job)
		}
		s.mu.Unlock()
		debug.Log("cron", "Delete: failed to persist removal of job %s: %v", id, err)
		return true, err
	}

	debug.Log("cron", "Delete: removed job %s", id)
	return true, nil
}

func (s *Scheduler) List() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, j.Snapshot())
	}
	return out
}

func (s *Scheduler) Get(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return j.Snapshot(), true
}

func (s *Scheduler) Update(id string, cronExpr *string, prompt *string, queueIfBusy *bool) (Job, error) {
	s.mu.Lock()
	job, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return Job{}, fmt.Errorf("job %q not found", id)
	}

	if cronExpr != nil {
		next, err := NextTime(*cronExpr, time.Now())
		if err != nil {
			s.mu.Unlock()
			return Job{}, fmt.Errorf("invalid cron expression %q: %w", *cronExpr, err)
		}
		second, _ := NextTime(*cronExpr, next)
		interval := second.Sub(next)
		if interval > 0 && interval < time.Duration(minCronIntervalMinutes)*time.Minute {
			s.mu.Unlock()
			return Job{}, fmt.Errorf("cron interval too short: %v (minimum %d minutes)", interval, minCronIntervalMinutes)
		}
	}

	origCron := job.CronExpr
	origPrompt := job.Prompt
	origQueue := job.QueueIfBusy
	origNextFire := job.NextFire

	if cronExpr != nil {
		job.CronExpr = *cronExpr
	}
	if prompt != nil {
		job.Prompt = *prompt
	}
	if queueIfBusy != nil {
		job.QueueIfBusy = *queueIfBusy
	}

	if cronExpr != nil {
		next, err := NextTime(job.CronExpr, time.Now())
		if err != nil {
			job.CronExpr = origCron
			s.mu.Unlock()
			return Job{}, err
		}
		if !job.Paused {
			job.NextFire = next
		}
	}
	newSnapshot := job.Snapshot()

	if timer, ok := s.timers[id]; ok {
		timer.Stop()
		delete(s.timers, id)
	}
	if !job.Paused {
		s.scheduleJobLocked(job)
	}
	s.mu.Unlock()

	if err := s.save(); err != nil {
		s.mu.Lock()
		job.CronExpr = origCron
		job.Prompt = origPrompt
		job.QueueIfBusy = origQueue
		if cronExpr != nil {
			if job.Paused {
				job.NextFire = time.Time{}
			} else if next, nerr := NextTime(origCron, time.Now()); nerr != nil {
				job.NextFire = origNextFire
				debug.Log("cron", "Update rollback: NextTime(%q) failed: %v; keeping prior NextFire", origCron, nerr)
			} else {
				job.NextFire = next
			}
		}
		if t, ok := s.timers[id]; ok {
			t.Stop()
			delete(s.timers, id)
		}
		if !job.Paused {
			if job.NextFire.After(time.Now()) {
				s.scheduleJobLocked(job)
			} else {
				debug.Log("cron", "Update rollback: job %s NextFire %v is not in the future; skipping timer rebuild to avoid an immediate AfterFunc(0) fire", id, job.NextFire)
			}
		}
		s.mu.Unlock()
		debug.Log("cron", "Update: failed to persist job %s: %v", id, err)
		return Job{}, err
	}

	debug.Log("cron", "Update: updated job %s", id)
	return newSnapshot, nil
}

func (s *Scheduler) Pause(id string) error {
	s.mu.Lock()
	job, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("job %q not found", id)
	}
	if job.Paused {
		s.mu.Unlock()
		return nil
	}
	job.Paused = true
	origNextFire := job.NextFire
	job.NextFire = time.Time{}
	if timer, ok := s.timers[id]; ok {
		timer.Stop()
		delete(s.timers, id)
	}
	s.mu.Unlock()

	if err := s.save(); err != nil {
		s.mu.Lock()
		job.Paused = false
		job.NextFire = origNextFire
		s.scheduleJobLocked(job)
		s.mu.Unlock()
		return err
	}
	debug.Log("cron", "Pause: paused job %s", id)
	return nil
}

func (s *Scheduler) Resume(id string) error {
	s.mu.Lock()
	job, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("job %q not found", id)
	}
	if !job.Paused {
		s.mu.Unlock()
		return nil
	}
	job.Paused = false
	// Wake channel semantics (#5273): an explicit resume also clears the
	// no-diff streak and the auto-pause reason.
	job.NoDiffStreak = 0
	job.PausedReason = ""

	next, err := NextTime(job.CronExpr, time.Now())
	if err != nil {
		job.Paused = true
		s.mu.Unlock()
		return fmt.Errorf("invalid cron expression in job %s: %w", id, err)
	}
	job.NextFire = next
	s.scheduleJobLocked(job)
	s.mu.Unlock()

	if err := s.save(); err != nil {
		s.mu.Lock()
		job.Paused = true
		job.NextFire = time.Time{}
		if t, ok := s.timers[id]; ok {
			t.Stop()
			delete(s.timers, id)
		}
		s.mu.Unlock()
		return err
	}
	debug.Log("cron", "Resume: resumed job %s", id)
	return nil
}

// SetEnqueue installs the plain enqueue and flushes whatever was parked while
// none was installed. A nil fn keeps the current one.
func (s *Scheduler) SetEnqueue(fn func(prompt string, queueIfBusy bool)) {
	s.mu.Lock()
	if fn != nil {
		s.enqueue = fn
	}
	s.mu.Unlock()
	s.flush()
}

// EnqueueMeta names the job a fired prompt belongs to.
type EnqueueMeta struct {
	ID        string
	Recurring bool
}

// SetEnqueueMeta installs the metadata-aware enqueue (see
// Scheduler.enqueueMeta) and flushes whatever was parked while no enqueue was
// installed. A nil fn keeps the current one.
func (s *Scheduler) SetEnqueueMeta(fn func(prompt string, queueIfBusy bool, meta EnqueueMeta)) {
	s.mu.Lock()
	if fn != nil {
		s.enqueueMeta = fn
	}
	s.mu.Unlock()
	s.flush()
}

// pendingEmit is one emission made while no enqueue was installed, parked in
// Scheduler.pending until a setter flushes it. hasMeta marks a job's emission
// (fireJob, Load's expired one-shot) so the flush can prefer the
// metadata-aware enqueue for it, as fireJob does.
type pendingEmit struct {
	prompt      string
	queueIfBusy bool
	meta        EnqueueMeta
	hasMeta     bool
}

// routeLocked returns the delivery of e through the enqueue installed right
// now - the metadata-aware one for a job's emission when present, else the
// plain one - or nil when e must stay parked. Callers hold s.mu; the returned
// closure must run without it (it enters the frontend, which may call back
// into the scheduler).
func (s *Scheduler) routeLocked(e pendingEmit) func() {
	if e.hasMeta && s.enqueueMeta != nil {
		meta := s.enqueueMeta
		return func() { meta(e.prompt, e.queueIfBusy, e.meta) }
	}
	if s.enqueue != nil {
		enqueue := s.enqueue
		return func() { enqueue(e.prompt, e.queueIfBusy) }
	}
	return nil
}

// deliver emits e now when an enqueue is installed, or parks it in pending
// until one is.
func (s *Scheduler) deliver(e pendingEmit) {
	s.mu.Lock()
	run := s.routeLocked(e)
	if run == nil {
		s.pending = append(s.pending, e)
	}
	s.mu.Unlock()
	if run != nil {
		run()
	}
}

// flush delivers the parked emissions that have a path now, in order, and
// leaves the rest parked ahead of anything that arrives meanwhile. Taking
// and putting back happen under one lock hold, so a setter running
// concurrently never misses an entry the other setter left behind.
func (s *Scheduler) flush() {
	s.mu.Lock()
	var due []func()
	held := s.pending[:0]
	for _, e := range s.pending {
		if run := s.routeLocked(e); run != nil {
			due = append(due, run)
			continue
		}
		held = append(held, e)
	}
	s.pending = held
	s.mu.Unlock()
	for _, run := range due {
		run()
	}
}

// Emit delivers a prompt that carries no job (the `watch:` triggers) through
// the plain enqueue only: the metadata-aware one would file it as a job with
// an empty id. With none installed the prompt is parked (tui2, before its
// shell exists) instead of being dropped (#6229).
func (s *Scheduler) Emit(prompt string, queueIfBusy bool) {
	s.deliver(pendingEmit{prompt: prompt, queueIfBusy: queueIfBusy})
}

func (s *Scheduler) scheduleJob(job *Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scheduleJobLocked(job)
}

func (s *Scheduler) scheduleJobLocked(job *Job) {
	if old, ok := s.timers[job.ID]; ok {
		old.Stop()
		delete(s.timers, job.ID)
	}
	s.generations[job.ID]++
	gen := s.generations[job.ID]

	delay := time.Until(job.NextFire)
	if delay < 0 {
		delay = 0
	}
	s.timers[job.ID] = time.AfterFunc(delay, func() {
		s.fireJob(job, gen)
	})
}

func (s *Scheduler) fireJob(job *Job, gen uint64) {
	defer func() {
		if r := recover(); r != nil {
			debug.Log("cron", "panic in timer callback for job %s: %v\n%s", job.ID, r, runtimedebug.Stack())
		}
	}()

	s.mu.Lock()
	if s.generations[job.ID] != gen {
		s.mu.Unlock()
		return
	}
	if _, exists := s.jobs[job.ID]; !exists {
		s.mu.Unlock()
		return
	}
	if last, ok := s.lastEnqueue[job.ID]; ok && time.Since(last) < 5*time.Second {
		debug.Log("cron", "debounced duplicate fire for job %s (last enqueue %s ago)", job.ID, time.Since(last).Round(time.Millisecond))
		if job.Recurring {
			next, err := NextTime(job.CronExpr, job.NextFire)
			if err != nil {
				delete(s.jobs, job.ID)
				delete(s.timers, job.ID)
				s.mu.Unlock()
				if err := s.save(); err != nil {
					debug.Log("cron", "failed to persist removal of broken job %s: %v", job.ID, err)
				} else {
					debug.Log("cron", "removed broken cron job %s (invalid expression: %s)", job.ID, job.CronExpr)
				}
				return
			}
			job.NextFire = next
			s.scheduleJobLocked(job)
		}
		s.mu.Unlock()
		return
	}
	prompt := job.Prompt
	queueIfBusy := job.QueueIfBusy
	now := time.Now()
	s.lastEnqueue[job.ID] = now
	job.LastFire = now
	job.FireCount++
	s.mu.Unlock()

	// #5753: the restart resume nudge is the handshake's delivery moment.
	// It fires in whatever process is alive 10-30s after the arm: in the new
	// image the outcome check confirms the swap; in the OLD image (exec
	// silently never happened) it must carry a loud ARMED-BUT-NOT-EXECUTED
	// alarm instead of presenting as a successful restart-plus-resume.
	// Evaluated lock-free (disk read) but before enqueue so the notice leads
	// the delivered prompt. job.ID is immutable per job object.
	if job.ID == RestartResumeNudgeID {
		if note, _ := restart.ArmOutcomeNotice(now); note != "" {
			prompt = note + "\n" + prompt
		}
	}

	// The metadata-aware enqueue when installed (tui2's inbox attributes the
	// run to its job), else the plain one (the daemon) - the same choice as
	// before, made under the lock; with neither installed yet the emission is
	// parked for the frontend instead of lost (#6229).
	s.deliver(pendingEmit{prompt: prompt, queueIfBusy: queueIfBusy, meta: EnqueueMeta{ID: job.ID, Recurring: job.Recurring}, hasMeta: true})

	s.mu.Lock()
	if s.generations[job.ID] != gen {
		s.mu.Unlock()
		return
	}
	if _, exists := s.jobs[job.ID]; !exists {
		s.mu.Unlock()
		return
	}
	if job.Recurring {
		next, err := NextTime(job.CronExpr, job.NextFire)
		if err != nil {
			delete(s.jobs, job.ID)
			delete(s.timers, job.ID)
			s.mu.Unlock()
			if err := s.save(); err != nil {
				debug.Log("cron", "failed to persist removal of broken job %s: %v", job.ID, err)
			} else {
				debug.Log("cron", "removed broken cron job %s (invalid expression: %s)", job.ID, job.CronExpr)
			}
			return
		}
		job.NextFire = next
		s.scheduleJobLocked(job)
	} else {
		persistRemoval := job.Persist
		delete(s.jobs, job.ID)
		delete(s.timers, job.ID)
		if persistRemoval {
			s.mu.Unlock()
			if err := s.save(); err != nil {
				debug.Log("cron", "failed to persist removal of one-shot job %s: %v", job.ID, err)
			}
			return
		}
	}
	s.mu.Unlock()
}

func (s *Scheduler) SetSession(storePath, oldStorePath, workspaceDir string) {
	if storePath == "" {
		return
	}

	s.mu.Lock()
	if s.storePath != "" {
		s.mu.Unlock()
		return
	}
	s.storePath = storePath
	s.mu.Unlock()

	MigrateWorkspaceJobs(oldStorePath, storePath, workspaceDir)

	s.Load()
}

func (s *Scheduler) SwitchSession(storePath, oldStorePath, workspaceDir string) {
	if storePath == "" {
		return
	}

	s.mu.Lock()
	for id, timer := range s.timers {
		timer.Stop()
		delete(s.timers, id)
	}
	for id := range s.jobs {
		delete(s.jobs, id)
	}
	for id := range s.generations {
		s.generations[id]++
	}
	s.nextID = 0
	s.storePath = storePath
	s.mu.Unlock()

	debug.Log("cron", "SwitchSession: cleared old jobs, bumped generations, rebinding to %s", storePath)

	MigrateWorkspaceJobs(oldStorePath, storePath, workspaceDir)

	s.Load()

	s.mu.Lock()
	s.lastEnqueue = make(map[string]time.Time)
	s.mu.Unlock()
}

func (s *Scheduler) Shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.patrolStop != nil {
		close(s.patrolStop)
		s.patrolStop = nil
	}
	for id, timer := range s.timers {
		timer.Stop()
		delete(s.timers, id)
	}
	for id := range s.jobs {
		delete(s.jobs, id)
	}
	for id := range s.lastEnqueue {
		delete(s.lastEnqueue, id)
	}
	// Parked emissions go with the scheduler: nothing is flushed after this,
	// so a frontend that is going away gets no late callback.
	s.pending = nil
}
