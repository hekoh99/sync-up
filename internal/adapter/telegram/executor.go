package telegram

import (
	"context"
	"sync"

	"github.com/go-telegram/bot/models"
)

type groupWork struct {
	update *models.Update
	run    func(context.Context)
}

// updateExecutor bounds admitted work and runs one item per group at a time.
type updateExecutor struct {
	mutex       sync.Mutex
	queues      map[string][]groupWork
	reserved    map[string]bool
	workCount   int
	ready       []string
	inFlight    map[int64]bool
	recent      map[int64]bool
	recentOrder []int64
	capacity    int
	recentLimit int
	stopping    bool
	aborted     bool
	changed     chan struct{}

	workContext context.Context
	cancelWork  context.CancelFunc
	workers     sync.WaitGroup
	handle      func(context.Context, string, *models.Update)
}

func newUpdateExecutor(
	workerCount, capacity, recentLimit int,
	handle func(context.Context, string, *models.Update),
) *updateExecutor {
	workContext, cancelWork := context.WithCancel(context.Background())
	executor := &updateExecutor{
		queues:      make(map[string][]groupWork),
		reserved:    make(map[string]bool),
		inFlight:    make(map[int64]bool),
		recent:      make(map[int64]bool),
		capacity:    capacity,
		recentLimit: recentLimit,
		changed:     make(chan struct{}),
		workContext: workContext,
		cancelWork:  cancelWork,
		handle:      handle,
	}

	for index := 0; index < workerCount; index++ {
		executor.workers.Add(1)
		go executor.runWorker()
	}

	return executor
}

func (executor *updateExecutor) submit(ctx context.Context, groupID string, update *models.Update) error {
	return executor.submitWork(ctx, groupID, groupWork{update: update})
}

func (executor *updateExecutor) submitInternal(ctx context.Context, groupID string, run func(context.Context)) error {
	return executor.submitWork(ctx, groupID, groupWork{run: run})
}

func (executor *updateExecutor) submitWork(ctx context.Context, groupID string, work groupWork) error {
	for {
		executor.mutex.Lock()
		if err := ctx.Err(); err != nil {
			executor.mutex.Unlock()
			return err
		}
		if executor.stopping {
			executor.mutex.Unlock()
			return ErrExecutorStopped
		}

		if retired, reserved := executor.reserved[groupID]; reserved {
			if retired {
				executor.mutex.Unlock()
				return errGroupRetired
			}

			changed := executor.changed
			executor.mutex.Unlock()

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-changed:
			}
			continue
		}
		if work.update != nil && (executor.inFlight[work.update.ID] || executor.recent[work.update.ID]) {
			executor.mutex.Unlock()
			return nil
		}

		if executor.workCount < executor.capacity {
			if _, exists := executor.queues[groupID]; !exists {
				executor.ready = append(executor.ready, groupID)
			}
			executor.queues[groupID] = append(executor.queues[groupID], work)
			executor.workCount++
			if work.update != nil {
				executor.inFlight[work.update.ID] = true
			}
			executor.notifyLocked()
			executor.mutex.Unlock()
			return nil
		}

		changed := executor.changed
		executor.mutex.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// reserveIdleGroup blocks new work and waits for already admitted work to
// finish before the duplicate identity is checked and migrated.
func (executor *updateExecutor) reserveIdleGroup(ctx context.Context, groupID string) error {
	executor.mutex.Lock()
	if err := ctx.Err(); err != nil {
		executor.mutex.Unlock()
		return err
	}

	if executor.stopping {
		executor.mutex.Unlock()
		return ErrExecutorStopped
	}

	if _, exists := executor.reserved[groupID]; exists {
		executor.mutex.Unlock()
		return ErrChatMappingConflict
	}

	executor.reserved[groupID] = false
	executor.notifyLocked()
	for {
		if err := ctx.Err(); err != nil {
			delete(executor.reserved, groupID)
			executor.notifyLocked()
			executor.mutex.Unlock()
			return err
		}

		if executor.stopping {
			delete(executor.reserved, groupID)
			executor.notifyLocked()
			executor.mutex.Unlock()
			return ErrExecutorStopped
		}

		if _, exists := executor.queues[groupID]; !exists {
			executor.mutex.Unlock()
			return nil
		}

		changed := executor.changed
		executor.mutex.Unlock()

		select {
		case <-ctx.Done():
		case <-changed:
		}

		executor.mutex.Lock()
	}
}

func (executor *updateExecutor) releaseGroup(groupID string, retired bool) {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()

	if retired {
		executor.reserved[groupID] = true
	} else {
		delete(executor.reserved, groupID)
	}

	executor.notifyLocked()
}

func (executor *updateExecutor) runWorker() {
	defer executor.workers.Done()

	for {
		executor.mutex.Lock()
		if executor.aborted || (executor.stopping && executor.workCount == 0) {
			executor.mutex.Unlock()
			return
		}

		if len(executor.ready) == 0 {
			changed := executor.changed
			executor.mutex.Unlock()
			<-changed
			continue
		}

		groupID := executor.ready[0]
		executor.ready[0] = ""
		executor.ready = executor.ready[1:]
		queue := executor.queues[groupID]
		work := queue[0]
		queue[0] = groupWork{}
		// Keep the group in queues while its worker owns the work, even if
		// nothing is pending. New submissions then wait for finish to make the
		// group ready again instead of starting a second worker for the group.
		executor.queues[groupID] = queue[1:]
		executor.mutex.Unlock()

		if work.update != nil {
			executor.handle(executor.workContext, groupID, work.update)
		} else {
			work.run(executor.workContext)
		}
		executor.finish(groupID, work)
	}
}

func (executor *updateExecutor) finish(groupID string, work groupWork) {
	executor.mutex.Lock()
	defer executor.mutex.Unlock()

	executor.workCount--
	if work.update != nil {
		updateID := work.update.ID
		delete(executor.inFlight, updateID)
		executor.recent[updateID] = true
		executor.recentOrder = append(executor.recentOrder, updateID)
		if len(executor.recentOrder) > executor.recentLimit {
			delete(executor.recent, executor.recentOrder[0])
			executor.recentOrder = executor.recentOrder[1:]
		}
	}

	if !executor.aborted && len(executor.queues[groupID]) > 0 {
		executor.ready = append(executor.ready, groupID)
	} else {
		delete(executor.queues, groupID)
	}

	executor.notifyLocked()
}

// shutdown stops admissions and drains accepted work until the deadline. On
// timeout it cancels running work, discards queued work, and waits for workers.
func (executor *updateExecutor) shutdown(ctx context.Context) error {
	executor.mutex.Lock()
	executor.stopping = true
	executor.notifyLocked()

	for executor.workCount > 0 {
		changed := executor.changed
		executor.mutex.Unlock()

		select {
		case <-changed:
			executor.mutex.Lock()
		case <-ctx.Done():
			executor.mutex.Lock()
			if executor.workCount == 0 {
				executor.mutex.Unlock()
				executor.workers.Wait()
				executor.cancelWork()
				return nil
			}

			executor.aborted = true
			for groupID, queue := range executor.queues {
				for _, work := range queue {
					executor.workCount--
					if work.update != nil {
						delete(executor.inFlight, work.update.ID)
					}
				}
				delete(executor.queues, groupID)
			}
			executor.ready = nil
			executor.notifyLocked()
			executor.mutex.Unlock()

			executor.cancelWork()
			executor.workers.Wait()
			return ctx.Err()
		}
	}

	executor.mutex.Unlock()
	executor.workers.Wait()
	executor.cancelWork()
	return nil
}

// notifyLocked broadcasts a state change without a blocking channel operation.
func (executor *updateExecutor) notifyLocked() {
	close(executor.changed)
	executor.changed = make(chan struct{})
}
