package cloudagent

import (
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// TaskState is an A2A task state; hxoad uses four of them.
type TaskState string

const (
	TaskWorking   TaskState = "working"
	TaskCompleted TaskState = "completed"
	TaskFailed    TaskState = "failed"
	TaskCanceled  TaskState = "canceled"
)

// Terminal reports a state no later reply changes.
func (s TaskState) Terminal() bool { return s != TaskWorking }

// MaxTasks caps the in-memory task map; the oldest go first.
const MaxTasks = 1000

// task maps an A2A task to the message it stands for.
type task struct {
	id     string // the sent message's id
	target Target
	state  TaskState
	reply  *proto.CloudMessage
	failed string
	at     time.Time
}

// apply moves a working task along with a fresh outcome.
func (t *task) apply(o Outcome) {
	if t.state.Terminal() {
		return
	}
	t.reply = o.Reply
	switch {
	case o.Pending:
		t.state = TaskWorking
	case o.Failed != "":
		t.state, t.failed = TaskFailed, o.Failed
	default:
		t.state = TaskCompleted
	}
	t.at = time.Now()
}

// taskMap holds tasks by id, capped at MaxTasks.
type taskMap struct {
	mu    sync.Mutex
	byID  map[string]*task
	order []string
}

func (m *taskMap) put(t task) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byID == nil {
		m.byID = map[string]*task{}
	}
	if _, ok := m.byID[t.id]; !ok {
		m.order = append(m.order, t.id)
	}
	m.byID[t.id] = &t
	for len(m.order) > MaxTasks {
		delete(m.byID, m.order[0])
		m.order = m.order[1:]
	}
}

// get is a copy of the task, ok false when unknown.
func (m *taskMap) get(id string) (task, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.byID[id]
	if !ok {
		return task{}, false
	}
	return *t, true
}

// update changes a task in place and returns the result.
func (m *taskMap) update(id string, fn func(*task)) (task, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.byID[id]
	if !ok {
		return task{}, false
	}
	fn(t)
	return *t, true
}

// The A2A 0.3 wire shapes hxoad emits.

type a2aPart struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type a2aMessage struct {
	Kind      string    `json:"kind"`
	Role      string    `json:"role"`
	MessageID string    `json:"messageId"`
	Parts     []a2aPart `json:"parts"`
	ContextID string    `json:"contextId,omitempty"`
	TaskID    string    `json:"taskId,omitempty"`
}

type a2aStatus struct {
	State     TaskState   `json:"state"`
	Message   *a2aMessage `json:"message,omitempty"`
	Timestamp string      `json:"timestamp"`
}

type a2aArtifact struct {
	ArtifactID string    `json:"artifactId"`
	Name       string    `json:"name,omitempty"`
	Parts      []a2aPart `json:"parts"`
}

type a2aTask struct {
	Kind      string        `json:"kind"`
	ID        string        `json:"id"`
	ContextID string        `json:"contextId"`
	Status    a2aStatus     `json:"status"`
	Artifacts []a2aArtifact `json:"artifacts,omitempty"`
}

type a2aStatusUpdate struct {
	Kind      string    `json:"kind"`
	TaskID    string    `json:"taskId"`
	ContextID string    `json:"contextId"`
	Status    a2aStatus `json:"status"`
	Final     bool      `json:"final"`
}

type a2aArtifactUpdate struct {
	Kind      string      `json:"kind"`
	TaskID    string      `json:"taskId"`
	ContextID string      `json:"contextId"`
	Artifact  a2aArtifact `json:"artifact"`
	LastChunk bool        `json:"lastChunk"`
}

func (t task) status() a2aStatus {
	st := a2aStatus{State: t.state, Timestamp: t.at.UTC().Format(time.RFC3339)}
	text := ""
	if t.reply != nil {
		text = t.reply.Text
	}
	if t.state == TaskFailed && text == "" {
		text = t.failed
	}
	if text != "" {
		id := t.id + "-reply"
		if t.reply != nil && t.reply.ID != "" {
			id = t.reply.ID
		}
		st.Message = &a2aMessage{Kind: "message", Role: "agent", MessageID: id, Parts: []a2aPart{{"text", text}}, ContextID: t.target.Session, TaskID: t.id}
	}
	return st
}

func (t task) artifact() a2aArtifact {
	text := ""
	if t.reply != nil {
		text = t.reply.Text
	}
	return a2aArtifact{ArtifactID: t.id + "-reply", Name: "reply", Parts: []a2aPart{{"text", text}}}
}

// wire is the task as A2A returns it; a completed one carries its reply as an artifact.
func (t task) wire() a2aTask {
	w := a2aTask{Kind: "task", ID: t.id, ContextID: t.target.Session, Status: t.status()}
	if t.state == TaskCompleted {
		w.Artifacts = []a2aArtifact{t.artifact()}
	}
	return w
}

func (t task) statusUpdate(final bool) a2aStatusUpdate {
	return a2aStatusUpdate{Kind: "status-update", TaskID: t.id, ContextID: t.target.Session, Status: t.status(), Final: final}
}

func (t task) artifactUpdate() a2aArtifactUpdate {
	return a2aArtifactUpdate{Kind: "artifact-update", TaskID: t.id, ContextID: t.target.Session, Artifact: t.artifact(), LastChunk: true}
}
