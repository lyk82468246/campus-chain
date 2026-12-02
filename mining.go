package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

var ErrJobNotFound = errors.New("mining job not found")

type MiningJob struct {
	ID         string     `json:"id"`
	Miner      string     `json:"miner"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Block      *Block     `json:"block,omitempty"`
	Error      string     `json:"error,omitempty"`
}
type miningTask struct {
	job    MiningJob
	cancel context.CancelFunc
}
type miningManager struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	worker func(context.Context, string) (Block, error)
	jobs   map[string]*miningTask
	order  []string
	wg     sync.WaitGroup
	closed bool
}

func newMiningManager(worker func(context.Context, string) (Block, error)) *miningManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &miningManager{ctx: ctx, cancel: cancel, worker: worker, jobs: map[string]*miningTask{}}
}
func terminalJob(status string) bool {
	return status == "completed" || status == "cancelled" || status == "failed"
}
func copyJob(job MiningJob) MiningJob {
	if job.FinishedAt != nil {
		finished := *job.FinishedAt
		job.FinishedAt = &finished
	}
	if job.Block != nil {
		block := cloneBlocks([]Block{*job.Block})[0]
		job.Block = &block
	}
	return job
}
func (m *miningManager) Start(miner string) (MiningJob, error) {
	miner, err := normalizeAddress(miner)
	if err != nil {
		return MiningJob{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return MiningJob{}, errors.New("node is shutting down")
	}
	active := 0
	for _, task := range m.jobs {
		if !terminalJob(task.job.Status) {
			active++
		}
	}
	if active >= 4 {
		return MiningJob{}, errors.New("at most four mining jobs may run concurrently")
	}
	if len(m.order) >= 128 {
		kept := []string{}
		for _, id := range m.order {
			if len(m.jobs) >= 128 && terminalJob(m.jobs[id].job.Status) {
				delete(m.jobs, id)
			} else {
				kept = append(kept, id)
			}
		}
		m.order = kept
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return MiningJob{}, err
	}
	id := hex.EncodeToString(random[:])
	ctx, cancel := context.WithCancel(m.ctx)
	task := &miningTask{job: MiningJob{ID: id, Miner: miner, Status: "running", StartedAt: time.Now()}, cancel: cancel}
	m.jobs[id] = task
	m.order = append(m.order, id)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		block, err := m.worker(ctx, miner)
		m.mu.Lock()
		defer m.mu.Unlock()
		now := time.Now()
		task.job.FinishedAt = &now
		if err == nil {
			task.job.Status = "completed"
			task.job.Block = &block
		} else {
			task.job.Error = err.Error()
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				task.job.Status = "cancelled"
			} else {
				task.job.Status = "failed"
			}
		}
	}()
	return copyJob(task.job), nil
}
func (m *miningManager) Get(id string) (MiningJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.jobs[id]
	if !ok {
		return MiningJob{}, ErrJobNotFound
	}
	return copyJob(task.job), nil
}
func (m *miningManager) Cancel(id string) (MiningJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.jobs[id]
	if !ok {
		return MiningJob{}, ErrJobNotFound
	}
	if !terminalJob(task.job.Status) {
		task.job.Status = "cancelling"
		task.cancel()
	}
	return copyJob(task.job), nil
}
func (m *miningManager) List() []MiningJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	jobs := []MiningJob{}
	for i := len(m.order) - 1; i >= 0; i-- {
		summary := m.jobs[m.order[i]].job
		summary.Block = nil
		jobs = append(jobs, copyJob(summary))
	}
	return jobs
}
func (m *miningManager) Close() { m.mu.Lock(); m.closed = true; m.cancel(); m.mu.Unlock(); m.wg.Wait() }
func (n *Node) Close() error {
	if n.mining != nil {
		n.mining.Close()
	}
	return n.FlushPeers()
}
