// Package daemon wires the keyhole daemon together: secret resolver, approval
// gate, backend manager, profile store, per-profile proxy endpoints, the data
// plane and the control socket.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/builtin"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/dataplane"
	"github.com/keyhole-mcp/keyhole/internal/events"
	desktop "github.com/keyhole-mcp/keyhole/internal/notify"
	"github.com/keyhole-mcp/keyhole/internal/paths"
	"github.com/keyhole-mcp/keyhole/internal/profile"
	"github.com/keyhole-mcp/keyhole/internal/proxy"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/secrets/keyring"
	"github.com/keyhole-mcp/keyhole/internal/secrets/onepassword"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// pruneInterval is how often stale profiles are pruned.
const pruneInterval = time.Hour

// Overrides replace real collaborators in tests. Zero fields mean the real
// ones.
type Overrides struct {
	Approver  approval.Approver
	GUI       approval.Approver // the dialog the default Approver shows
	Providers []secrets.Provider
	Now       func() time.Time
	Logger    *slog.Logger
	// Notifier replaces the desktop notifier when
	// notifications.desktop is on.
	Notifier events.Notifier
}

// live is the in-memory serving state of one profile.
type live struct {
	token   string
	eps     map[string]*proxy.Endpoint
	builtin *builtin.Server // served as spec.ReservedName
}

type daemon struct {
	cfg      config.Config
	now      func() time.Time
	log      *slog.Logger
	resolver *secrets.Resolver
	gate     *approval.Gate
	queue    *approval.CLIQueue // nil unless approval.headless == "cli"
	mgr      *backend.Manager
	store    *profile.Store
	addr     string // actual data-plane address
	events   *events.Recorder

	mu     sync.RWMutex
	closed bool           // set by closeAll; later mutations fail
	ops    sync.WaitGroup // running mutations; closeAll waits for them
	live   map[string]*live
	locks  map[string]*sync.Mutex // per-profile apply/remove serialization; only for valid ids
}

// Run builds the daemon, serves the data plane and the control socket until
// ctx is cancelled, then shuts everything down.
func Run(ctx context.Context, cfg config.Config, dirs paths.Dirs, deps Overrides) error {
	d := &daemon{cfg: cfg, now: deps.Now, log: deps.Logger, live: map[string]*live{}, locks: map[string]*sync.Mutex{}}
	if d.now == nil {
		d.now = time.Now
	}
	if d.log == nil {
		d.log = slog.Default()
	}

	if deps.Providers != nil {
		d.resolver = secrets.NewResolver(deps.Providers, time.Duration(cfg.Timeouts.SecretCache), d.now)
	} else {
		onepassword.TokenLookup = keyring.Lookup
		onepassword.PromptHint = onepassword.HardenedPromptHint(runtime.GOOS)
		r, err := secrets.Build(cfg)
		if err != nil {
			return err
		}
		d.resolver = r
	}

	if cfg.Approval.Headless == "cli" {
		d.queue = approval.NewCLIQueue()
	}
	approver := deps.Approver
	if approver == nil {
		gui := deps.GUI
		if gui == nil {
			gui = approval.GUI{}
		}
		approver = guiApprover{gui: gui, cli: d.queue}
	}
	var notifier events.Notifier
	if cfg.Notifications.Desktop {
		notifier = deps.Notifier
		if notifier == nil {
			notifier = desktop.New()
		}
	}
	d.events = events.NewRecorder(events.Options{Notifier: notifier, Now: d.now, Log: d.log})
	defer d.events.Close()

	d.gate = approval.NewGate(approver, cfg.Approval, time.Duration(cfg.Timeouts.Approval))
	d.mgr = backend.NewManager(backend.Deps{Resolver: d.resolver, Gate: d.gate, Env: cfg.Env, Now: d.now, Log: d.log, Report: d.report},
		time.Duration(cfg.Timeouts.BackendIdle))
	defer d.mgr.Close()

	store, err := profile.Open(dirs.ProfilesFile())
	if err != nil {
		return err
	}
	d.store = store
	defer func() {
		if err := store.Flush(); err != nil {
			d.log.Error("flush profiles", "err", err)
		}
	}()

	if err := paths.Ensure(dirs.Runtime); err != nil {
		return err
	}
	dln, err := dataplane.Listen(cfg.Listen)
	if err != nil {
		return err
	}
	d.addr = dln.Addr().String()
	cln, err := control.ListenReport(dirs.SocketPath(), d.report)
	if err != nil {
		_ = dln.Close()
		return err
	}

	for _, p := range store.List() {
		d.live[p.ID] = &live{token: p.Token, eps: d.endpoints(p, nil, nil), builtin: d.newBuiltin(p.ID)}
	}
	defer d.closeAll()
	d.prune()

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	serve := func(name string, f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				errs <- fmt.Errorf("%s: %w", name, err)
			}
			stop()
		}()
	}
	serve("data plane", func() error {
		return dataplane.ServeListener(sctx, dln, dataplane.NewHandler(d, d.addr, dataplane.WithReport(d.report)))
	})
	serve("control", func() error { return control.ServeListener(sctx, cln, control.NewHandler(d)) })
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(pruneInterval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				_, _ = d.Prune()
			case <-sctx.Done():
				return
			}
		}
	}()

	notify("READY=1")
	d.log.Info("keyhole daemon ready", "listen", d.addr, "socket", dirs.SocketPath())
	<-sctx.Done()
	notify("STOPPING=1")
	d.log.Info("keyhole daemon stopping")
	wg.Wait()
	close(errs)
	var all []error
	for err := range errs {
		all = append(all, err)
	}
	return errors.Join(all...)
}

// guiApprover shows the native dialog; without a GUI it hands the request to
// the CLI queue when one is configured.
type guiApprover struct {
	gui approval.Approver
	cli *approval.CLIQueue
}

func (a guiApprover) Ask(ctx context.Context, r approval.Request) (bool, error) {
	ok, err := a.gui.Ask(ctx, r)
	if errors.Is(err, approval.ErrNoGUI) && a.cli != nil {
		return a.cli.Ask(ctx, r)
	}
	return ok, err
}

func (a guiApprover) Pending() []approval.PendingEntry {
	if a.cli == nil {
		return nil
	}
	return a.cli.Pending()
}

// Lookup implements dataplane.Registry.
func (d *daemon) Lookup(profileID, server string) (dataplane.Endpoint, string, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	l := d.live[profileID]
	if l == nil {
		return nil, "", false
	}
	if server == spec.ReservedName {
		if l.builtin == nil {
			return nil, "", false // never a typed nil inside the interface
		}
		return l.builtin, l.token, true
	}
	ep, ok := l.eps[server]
	if !ok || ep == nil {
		return nil, "", false // never a typed nil inside the interface
	}
	return ep, l.token, true
}

// Touch implements dataplane.Registry.
func (d *daemon) Touch(profileID string) { d.store.Touch(profileID, d.now()) }

// endpoints builds the endpoints of p, reusing those in keep (by name) unless
// the name is in rebuild.
func (d *daemon) endpoints(p profile.Profile, keep map[string]*proxy.Endpoint, rebuild []string) map[string]*proxy.Endpoint {
	eps := make(map[string]*proxy.Endpoint, len(p.Spec.MCPServers))
	for name, s := range p.Spec.MCPServers {
		if name == spec.ReservedName {
			// Stored before the name was reserved: the built-in server takes it.
			d.log.Warn("profile has a user server named keyhole, which is reserved for the built-in server; it is not served until renamed in keyhole.json",
				"profile", p.ID)
			continue
		}
		if ep := keep[name]; ep != nil && !slices.Contains(rebuild, name) {
			eps[name] = ep
			continue
		}
		eps[name] = proxy.New(d.mgr, backend.Def{
			Key:        backend.Key{Profile: p.ID, Server: name},
			ProjectDir: p.ProjectDir,
			Spec:       s,
		}, time.Duration(d.cfg.Timeouts.Elicitation))
	}
	return eps
}

// begin registers a mutation; it fails once shutdown has begun.
func (d *daemon) begin() (func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, control.Errorf(http.StatusServiceUnavailable, "keyhole daemon is shutting down")
	}
	d.ops.Add(1)
	return d.ops.Done, nil
}

// closeAll rejects new mutations, waits for running ones, then closes every
// endpoint.
func (d *daemon) closeAll() {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.ops.Wait()
	d.mu.Lock()
	all := d.live
	d.live = map[string]*live{}
	d.mu.Unlock()
	for _, l := range all {
		for _, ep := range l.eps {
			ep.Close()
		}
	}
}

func (d *daemon) lock(id string) func() {
	d.mu.Lock()
	m := d.locks[id]
	if m == nil {
		m = &sync.Mutex{}
		d.locks[id] = m
	}
	d.mu.Unlock()
	m.Lock()
	return m.Unlock
}

func (d *daemon) url(id, name string) string {
	return "http://" + d.addr + "/p/" + id + "/" + name + "/mcp"
}

// Apply implements control.Service.
func (d *daemon) Apply(ctx context.Context, id string, req control.ApplyRequest) (control.ApplyResponse, error) {
	end, err := d.begin()
	if err != nil {
		return control.ApplyResponse{}, err
	}
	defer end()
	if !filepath.IsAbs(req.ProjectDir) {
		return control.ApplyResponse{}, control.Errorf(http.StatusBadRequest, "projectDir must be an absolute path")
	}
	want, err := profile.ID(req.ProjectDir)
	if err != nil {
		return control.ApplyResponse{}, control.Errorf(http.StatusBadRequest, "%v", err)
	}
	if want != id {
		return control.ApplyResponse{}, control.Errorf(http.StatusBadRequest, "profile id %q does not match projectDir (want %q)", id, want)
	}
	if err := req.Spec.Validate(); err != nil {
		return control.ApplyResponse{}, control.Errorf(http.StatusBadRequest, "invalid spec: %v", err)
	}
	dir, err := filepath.EvalSymlinks(req.ProjectDir) // canonical, as hashed into the id
	if err != nil {
		return control.ApplyResponse{}, control.Errorf(http.StatusBadRequest, "resolve projectDir: %v", err)
	}
	unlock := d.lock(id)
	defer unlock()

	old, exists := d.store.Get(id)
	if exists && old.ProjectDir != dir {
		// Profile ids are a short hash: never let a colliding project take
		// over another project's profile, token and approvals.
		return control.ApplyResponse{}, control.Errorf(http.StatusConflict,
			"profile id %q already belongs to project %s; remove that profile first (keyhole remove in %s)", id, old.ProjectDir, old.ProjectDir)
	}
	added, removed, changed := profile.Diff(old.Spec, req.Spec)
	status := map[string]control.ServerStatus{}
	// Every local server and every server with references goes through the
	// gate: a remembered approval passes silently, anything else asks (or
	// reports the denial). Remote servers without references skip it.
	for _, name := range sortedNames(req.Spec) {
		s := req.Spec.MCPServers[name]
		// A reference no enabled provider can resolve fails at every start:
		// report it now and do not ask for an approval that cannot help.
		if msg := builtin.MissingProvider(name, s, d.resolver.Schemes()); msg != "" {
			status[name] = control.ServerStatus{Status: control.StatusError, Error: msg}
			continue
		}
		r, err := approval.NewRequest(id, dir, name, s)
		if err == nil && !r.NeedsApproval() {
			continue
		}
		st := control.ServerStatus{Status: control.StatusReady}
		if err == nil {
			err = d.gate.Check(ctx, r)
		}
		switch {
		case err == nil:
		case errors.Is(err, approval.ErrDenied), errors.Is(err, approval.ErrAutoDenied):
			st = control.ServerStatus{Status: control.StatusDenied, Error: err.Error()}
		default:
			st = control.ServerStatus{Status: control.StatusError, Error: err.Error()}
		}
		status[name] = st
	}
	if err := ctx.Err(); err != nil {
		return control.ApplyResponse{}, err
	}

	token := old.Token
	if token == "" {
		token = profile.NewToken()
	}
	cur, _ := d.store.Get(id) // LastUsed may have moved while the gate waited
	p := profile.Profile{
		ID: id, ProjectDir: dir, Token: token, Spec: req.Spec,
		Harnesses: old.Harnesses, LastUsed: cur.LastUsed, Updated: d.now(),
	}
	if err := d.store.Put(p); err != nil {
		return control.ApplyResponse{}, fmt.Errorf("store profile: %w", err)
	}

	gone := append(slices.Clone(removed), changed...)
	// d.live[id] cannot change between here and the swap: the profile lock
	// keeps out other applies and removes of this profile, and begin() keeps
	// closeAll from clearing d.live until this apply ends.
	d.mu.RLock()
	var bs *builtin.Server
	if l := d.live[id]; l != nil {
		bs = l.builtin
	}
	d.mu.RUnlock()
	if bs == nil {
		bs = d.newBuiltin(id)
	}
	d.mu.Lock()
	var prev map[string]*proxy.Endpoint
	if l := d.live[id]; l != nil {
		prev = l.eps
	}
	eps := d.endpoints(p, prev, changed)
	d.live[id] = &live{token: token, eps: eps, builtin: bs}
	d.mu.Unlock()
	for _, name := range gone {
		if ep := prev[name]; ep != nil {
			ep.Close()
		}
		d.mgr.StopServer(backend.Key{Profile: id, Server: name})
	}
	for _, name := range removed {
		d.gate.Revoke(id, name)
	}
	d.log.Info("profile applied", "profile", id, "added", added, "removed", removed, "changed", changed)

	resp := control.ApplyResponse{Profile: id, Servers: map[string]control.ServerStatus{}, Harnesses: old.Harnesses}
	if resp.Harnesses == nil {
		resp.Harnesses = map[string][]string{}
	}
	for name := range req.Spec.MCPServers {
		st, ok := status[name]
		if !ok {
			st.Status = control.StatusReady
		}
		st.URL = d.url(id, name)
		st.Headers = map[string]string{"Authorization": "Bearer " + token}
		resp.Servers[name] = st
	}
	resp.Servers[spec.ReservedName] = control.ServerStatus{Status: control.StatusReady, URL: d.url(id, spec.ReservedName),
		Headers: map[string]string{"Authorization": "Bearer " + token}}
	return resp, nil
}

func (d *daemon) newBuiltin(id string) *builtin.Server { return builtin.New(id, builtinState{d}) }

// builtinState is the read-only view of the daemon that the built-in server
// gets: no tokens, no secret values, nothing of other profiles.
type builtinState struct{ d *daemon }

func (b builtinState) Schemes() []string { return b.d.resolver.Schemes() }

func (b builtinState) StoredSpec(id string) (spec.File, bool) {
	p, ok := b.d.store.Get(id) // Get returns a copy
	return p.Spec, ok
}

func (builtinState) LookPath(file string) (string, error) { return exec.LookPath(file) }

func (b builtinState) Profile(id string) (builtin.ProfileInfo, bool) {
	p, ok := b.d.store.Get(id)
	if !ok {
		return builtin.ProfileInfo{}, false
	}
	return builtin.ProfileInfo{ProjectDir: p.ProjectDir, Applied: p.Updated, Spec: p.Spec}, true
}

func (b builtinState) Headless() string { return b.d.cfg.Approval.Headless }

// Facts builds the approval request as Acquire does (which hashes a local
// server's executable, through the gate's cache) and reads the gate's and the
// manager's state for it; nothing is asked, started or resolved.
func (b builtinState) Facts(id, name string, s spec.Server) builtin.ServerFacts {
	f := builtin.ServerFacts{Backend: b.d.mgr.State(backend.Key{Profile: id, Server: name})}
	p, ok := b.d.store.Get(id)
	if !ok {
		return f
	}
	r, err := approval.NewRequest(id, p.ProjectDir, name, s)
	if err != nil {
		f.RequestErr, f.NotFound = err.Error(), errors.Is(err, exec.ErrNotFound)
		return f
	}
	f.NeedsApproval = r.NeedsApproval()
	f.Gate = b.d.gate.State(r)
	for _, pe := range b.d.gate.Pending() {
		if pe.Request.Profile == id && pe.Request.Server == name && pe.Request.SpecHash == r.SpecHash && pe.Request.ExecSHA256 == r.ExecSHA256 {
			f.PendingID = pe.ID
		}
	}
	return f
}

// Remove implements control.Service.
func (d *daemon) Remove(id string) error {
	end, err := d.begin()
	if err != nil {
		return err
	}
	defer end()
	if _, ok := d.store.Get(id); !ok {
		return control.Errorf(http.StatusNotFound, "no profile %q", id)
	}
	unlock := d.lock(id)
	defer unlock()
	return d.remove(id)
}

// remove deletes the profile and tears it down; the caller holds its lock.
func (d *daemon) remove(id string) error {
	p, ok := d.store.Get(id)
	if !ok {
		return control.Errorf(http.StatusNotFound, "no profile %q", id)
	}
	if err := d.store.Delete(id); err != nil {
		return fmt.Errorf("delete profile: %w", err)
	}
	d.mu.Lock()
	l := d.live[id]
	delete(d.live, id)
	d.mu.Unlock()
	if l != nil {
		for _, ep := range l.eps {
			ep.Close()
		}
	}
	d.mgr.StopProfile(id)
	for name := range p.Spec.MCPServers {
		d.gate.Revoke(id, name)
	}
	d.log.Info("profile removed", "profile", id)
	return nil
}

// SetHarnesses implements control.Service.
func (d *daemon) SetHarnesses(id string, managed map[string][]string) error {
	end, err := d.begin()
	if err != nil {
		return err
	}
	defer end()
	if _, ok := d.store.Get(id); !ok {
		return control.Errorf(http.StatusNotFound, "no profile %q", id)
	}
	unlock := d.lock(id)
	defer unlock()
	p, ok := d.store.Get(id)
	if !ok {
		return control.Errorf(http.StatusNotFound, "no profile %q", id)
	}
	if p.Harnesses == nil {
		p.Harnesses = map[string][]string{}
	}
	maps.Copy(p.Harnesses, managed) // p is a copy, and Put stores another
	if err := d.store.Put(p); err != nil {
		return fmt.Errorf("store profile: %w", err)
	}
	return nil
}

// Prune implements control.Service.
func (d *daemon) Prune() ([]string, error) {
	end, err := d.begin()
	if err != nil {
		return []string{}, err
	}
	defer end()
	return d.prune(), nil
}

// prune removes prunable profiles; callers hold a begin() registration or
// run before serving.
func (d *daemon) prune() []string {
	removed := []string{}
	maxAge := time.Duration(d.cfg.PruneAfter)
	for _, p := range d.store.List() {
		if !profile.Prunable(p, d.now(), maxAge) {
			continue
		}
		unlock := d.lock(p.ID)
		cur, ok := d.store.Get(p.ID)
		if ok && profile.Prunable(cur, d.now(), maxAge) {
			if err := d.remove(p.ID); err != nil {
				d.log.Error("prune profile", "profile", p.ID, "err", err)
			} else {
				removed = append(removed, p.ID)
			}
		}
		unlock()
	}
	if len(removed) > 0 {
		d.log.Info("pruned profiles", "profiles", removed)
	}
	return removed
}

// List implements control.Service.
func (d *daemon) List() []control.ProfileStatus {
	ps := d.store.List()
	out := make([]control.ProfileStatus, 0, len(ps))
	for _, p := range ps {
		names := sortedNames(p.Spec)
		if p.Harnesses == nil {
			p.Harnesses = map[string][]string{} // null would mean a daemon that does not know harnesses
		}
		out = append(out, control.ProfileStatus{
			ID: p.ID, ProjectDir: p.ProjectDir, Servers: names,
			Harnesses: p.Harnesses, LastUsed: p.LastUsed, Updated: p.Updated,
		})
	}
	return out
}

// Status implements control.Service.
func (d *daemon) Status() control.StatusResponse {
	evs, dropped := d.events.List()
	return control.StatusResponse{
		Profiles:      d.List(),
		Backends:      d.mgr.Stats(),
		Providers:     d.resolver.Schemes(),
		Pending:       d.gate.Pending(),
		Events:        evs,
		EventsDropped: dropped,
	}
}

// AckEvents implements control.Service.
func (d *daemon) AckEvents(upTo uint64) { d.events.Ack(upTo) }

// report records a security event, filling in the profile's project
// directory and, for an auto-deny, the denial limit.
func (d *daemon) report(k events.Kind, s events.Source) {
	if s.Project == "" && s.Profile != "" && d.store != nil {
		if p, ok := d.store.Get(s.Profile); ok {
			s.Project = p.ProjectDir
		}
	}
	if k == events.AutoDenied && s.Detail == "" {
		s.Detail = strconv.Itoa(d.cfg.Approval.MaxDenials)
	}
	d.events.Report(k, s)
}

// FlushSecrets implements control.Service.
func (d *daemon) FlushSecrets() { d.resolver.Flush() }

// Approvals implements control.Service.
func (d *daemon) Approvals() control.ApprovalsResponse {
	return control.ApprovalsResponse{Approved: d.gate.List(), Pending: d.gate.Pending()}
}

// Revoke implements control.Service. It also stops the server's backend so no
// process keeps the secrets it was started with.
func (d *daemon) Revoke(profileID, server string) error {
	p, ok := d.store.Get(profileID)
	if !ok {
		return control.Errorf(http.StatusNotFound, "no profile %q", profileID)
	}
	if _, ok := p.Spec.MCPServers[server]; !ok {
		return control.Errorf(http.StatusNotFound, "profile %q has no server %q", profileID, server)
	}
	d.gate.Revoke(profileID, server)
	d.mgr.StopServer(backend.Key{Profile: profileID, Server: server})
	return nil
}

// Approve implements control.Service.
func (d *daemon) Approve(id string) error { return d.decide(id, true) }

// Deny implements control.Service.
func (d *daemon) Deny(id string) error { return d.decide(id, false) }

func (d *daemon) decide(id string, ok bool) error {
	if d.queue == nil {
		return control.Errorf(http.StatusForbidden, "CLI approval is disabled (set approval.headless = \"cli\")")
	}
	var err error
	if ok {
		err = d.queue.Approve(id)
	} else {
		err = d.queue.Deny(id)
	}
	if err != nil {
		return control.Errorf(http.StatusNotFound, "%v", err)
	}
	return nil
}

func sortedNames(f spec.File) []string {
	names := make([]string, 0, len(f.MCPServers))
	for n := range f.MCPServers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
