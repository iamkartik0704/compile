package dap

type StartResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type CallFrame struct {
	Name string `json:"name"`
	Line int    `json:"line"`
	ID   string `json:"id"`
}

type PausedEvent struct {
	Line       int         `json:"line"`
	CallFrames []CallFrame `json:"callFrames,omitempty"`
}

type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type"`
}

type Callbacks struct {
	OnPaused func(PausedEvent)
	OnOutput func(string)
	OnError  func(string)
	OnExit   func()
}

type Adapter interface {
	Start(breakpoints []int) error
	Stop()
	Continue() error
	StepOver() error
	StepIn() error
	StepOut() error
	Evaluate(expression string) (string, error)
	GetVariables() ([]Variable, error)
}
