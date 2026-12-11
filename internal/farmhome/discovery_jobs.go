package farmhome

import (
	"context"
	"sync"
	"time"
)

const discoveryJobLifetime = 5 * time.Minute

type discoveryJob struct {
	ID        string
	Kind      string
	Status    string
	Result    any
	Error     string
	CreatedAt time.Time
}

var discoveryJobStore = struct {
	sync.Mutex
	jobs map[string]discoveryJob
}{
	jobs: make(map[string]discoveryJob),
}

func startDiscoveryJob(kind string, run func(context.Context) (any, error)) discoveryJob {
	now := time.Now().UTC()
	job := discoveryJob{
		ID:        randomID(),
		Kind:      kind,
		Status:    "scanning",
		CreatedAt: now,
	}
	discoveryJobStore.Lock()
	cleanupDiscoveryJobsLocked(now)
	discoveryJobStore.jobs[job.ID] = job
	discoveryJobStore.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
		defer cancel()
		result, err := run(ctx)
		discoveryJobStore.Lock()
		current := discoveryJobStore.jobs[job.ID]
		if err != nil {
			current.Status = "error"
			current.Error = err.Error()
		} else {
			current.Status = "complete"
			current.Result = result
		}
		discoveryJobStore.jobs[job.ID] = current
		discoveryJobStore.Unlock()
	}()
	return job
}

func getDiscoveryJob(id, kind string) (discoveryJob, bool) {
	if id == "" {
		return discoveryJob{}, false
	}
	discoveryJobStore.Lock()
	defer discoveryJobStore.Unlock()
	cleanupDiscoveryJobsLocked(time.Now().UTC())
	job, ok := discoveryJobStore.jobs[id]
	if !ok || job.Kind != kind {
		return discoveryJob{}, false
	}
	return job, true
}

func cleanupDiscoveryJobsLocked(now time.Time) {
	for id, job := range discoveryJobStore.jobs {
		if now.Sub(job.CreatedAt) > discoveryJobLifetime {
			delete(discoveryJobStore.jobs, id)
		}
	}
}
