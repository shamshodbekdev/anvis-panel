package agent

import "context"

// Accounts' containers (docs/HOSTING-CONTAINERS.md): the account's processes run in its own
// container with its plan's limits; what runs there is written by ContainerApps.

// ContainerLimits are the plan's limits as the container takes them.
type ContainerLimits struct {
	CPU      int `json:"cpu"`       // % of one core (100 = one core)
	MemoryMB int `json:"memory_mb"` // memory, swap off
	IOKBps   int `json:"io_kbps"`   // 0: none
	NProc    int `json:"nproc"`     // processes and threads
}

// EnsureContainer makes, updates or stops (suspended) the account's container; it answers
// what it did: created, recreated, updated, started, stopped or unchanged.
func (c *Client) EnsureContainer(ctx context.Context, account string, l ContainerLimits, suspended bool) (string, error) {
	var out struct {
		Action string `json:"action"`
	}
	err := c.Call(ctx, "container.ensure", map[string]any{"account": account, "limits": l, "suspended": suspended}, &out)
	return out.Action, err
}

// RemoveContainer removes the account's container (its home stays).
func (c *Client) RemoveContainer(ctx context.Context, account string) error {
	return c.Call(ctx, "container.remove", map[string]any{"account": account}, nil)
}

// App is one program anvis-init keeps running in the account's container.
type App struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Cwd     string            `json:"cwd,omitempty"` // absolute, inside the home; "" = the home
	Python  string            `json:"python,omitempty"`
	Node    string            `json:"node,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Socket  bool              `json:"socket"` // listens on ~/.anvis/run/<name>.sock
	Enabled bool              `json:"enabled"`
}

// ContainerApps is everything that runs in the account's container.
type ContainerApps struct {
	PHP            []string `json:"php"` // versions the account's sites use: an FPM master each
	PHPMaxChildren int      `json:"php_max_children,omitempty"`
	Apps           []App    `json:"apps"`
	RedisMB        int      `json:"-"` // 0: no Redis
}

// SetContainerApps writes what runs in the account's container; a running container takes it
// at once (reloaded), a stopped one when it starts.
func (c *Client) SetContainerApps(ctx context.Context, account string, a ContainerApps) (bool, error) {
	args := map[string]any{"account": account, "php": nonNil(a.PHP), "apps": nonNilApps(a.Apps)}
	if a.PHPMaxChildren > 0 {
		args["php_max_children"] = a.PHPMaxChildren
	}
	if a.RedisMB > 0 {
		args["redis"] = map[string]any{"enabled": true, "maxmemory_mb": a.RedisMB}
	}
	var out struct {
		Reloaded bool `json:"reloaded"`
	}
	err := c.Call(ctx, "container.apps", args, &out)
	return out.Reloaded, err
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func nonNilApps(v []App) []App {
	if v == nil {
		return []App{}
	}
	return v
}

// AppState is what anvis-init says of one program.
type AppState struct {
	Name     string `json:"name"`
	Running  bool   `json:"running"`
	PID      int    `json:"pid"`
	Since    int64  `json:"since"` // unix seconds, while running
	Restarts int    `json:"restarts"`
}

// ContainerAppsState lists what runs in the account's container.
func (c *Client) ContainerAppsState(ctx context.Context, account string) ([]AppState, error) {
	var out struct {
		Procs []AppState `json:"procs"`
	}
	err := c.Call(ctx, "container.apps.status", map[string]any{"account": account}, &out)
	return out.Procs, err
}

// RestartApp restarts one program (an app, php<ver> or redis).
func (c *Client) RestartApp(ctx context.Context, account, name string) error {
	return c.Call(ctx, "container.app.restart", map[string]any{"account": account, "name": name}, nil)
}

// AppLog is the end of a program's log (at most 64 KiB).
func (c *Client) AppLog(ctx context.Context, account, name string) (string, error) {
	var out struct {
		Text string `json:"text"`
	}
	err := c.Call(ctx, "container.app.log", map[string]any{"account": account, "name": name}, &out)
	return out.Text, err
}

// SetSSHAccess lets the account in over SSH and SFTP (into its container), or not.
func (c *Client) SetSSHAccess(ctx context.Context, account string, enabled bool) error {
	return c.Call(ctx, "ssh.access", map[string]any{"account": account, "enabled": enabled}, nil)
}
