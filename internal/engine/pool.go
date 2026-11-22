package engine

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/liuguilai/ziwei/internal/version"
)

//go:embed chart-engine.js
var engineFS embed.FS

// Pool runs the frozen chart bundle. A goja.Runtime is not safe for concurrent use.
type Pool struct {
	timeout time.Duration
	mu      sync.Mutex
	idle    []*goja.Runtime
	script  string
	max     int
	out     int
}

func NewPool(size int, timeout time.Duration) (*Pool, error) {
	b, err := engineFS.ReadFile("chart-engine.js")
	if err != nil {
		return nil, err
	}
	if size < 1 {
		size = 1
	}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	p := &Pool{timeout: timeout, script: string(b), max: size}
	for i := 0; i < size; i++ {
		vm, err := p.newVM()
		if err != nil {
			return nil, err
		}
		p.idle = append(p.idle, vm)
	}
	return p, nil
}

func (p *Pool) newVM() (*goja.Runtime, error) {
	vm := goja.New()
	console := vm.NewObject()
	noop := func(goja.FunctionCall) goja.Value { return goja.Undefined() }
	for _, name := range []string{"log", "warn", "error", "info", "debug"} {
		if err := console.Set(name, noop); err != nil {
			return nil, err
		}
	}
	if err := vm.Set("console", console); err != nil {
		return nil, err
	}
	if _, err := vm.RunString(p.script); err != nil {
		return nil, fmt.Errorf("load chart engine: %w", err)
	}
	return vm, nil
}

func (p *Pool) acquire(ctx context.Context) (*goja.Runtime, error) {
	p.mu.Lock()
	if n := len(p.idle); n > 0 {
		vm := p.idle[n-1]
		p.idle = p.idle[:n-1]
		p.out++
		p.mu.Unlock()
		return vm, nil
	}
	if p.out < p.max {
		p.out++
		p.mu.Unlock()
		vm, err := p.newVM()
		if err != nil {
			p.mu.Lock()
			p.out--
			p.mu.Unlock()
			return nil, err
		}
		return vm, nil
	}
	p.mu.Unlock()
	t := time.NewTimer(50 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-t.C:
			p.mu.Lock()
			if n := len(p.idle); n > 0 {
				vm := p.idle[n-1]
				p.idle = p.idle[:n-1]
				p.out++
				p.mu.Unlock()
				return vm, nil
			}
			p.mu.Unlock()
			t.Reset(50 * time.Millisecond)
		}
	}
}

func (p *Pool) release(vm *goja.Runtime, broken bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.out--
	if broken {
		return
	}
	p.idle = append(p.idle, vm)
}

func (p *Pool) callJSON(ctx context.Context, fnName string, args ...any) (out string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	vm, err := p.acquire(ctx)
	if err != nil {
		return "", err
	}
	broken := false
	stop := make(chan struct{})
	go func() {
		timer := time.NewTimer(p.timeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			vm.Interrupt("chart engine timeout")
		case <-ctx.Done():
			vm.Interrupt("context canceled")
		case <-stop:
		}
	}()
	defer func() {
		close(stop)
		vm.ClearInterrupt()
		if rec := recover(); rec != nil {
			broken = true
			err = fmt.Errorf("chart engine panic: %v", rec)
		}
		p.release(vm, broken)
	}()
	obj := vm.Get("XingxuEngine")
	if obj == nil {
		broken = true
		return "", fmt.Errorf("XingxuEngine missing")
	}
	fn, ok := goja.AssertFunction(obj.ToObject(vm).Get(fnName))
	if !ok {
		broken = true
		return "", fmt.Errorf("%s missing", fnName)
	}
	vals := make([]goja.Value, len(args))
	for i, a := range args {
		vals[i] = vm.ToValue(a)
	}
	v, callErr := fn(goja.Undefined(), vals...)
	if callErr != nil {
		broken = true
		return "", callErr
	}
	return v.String(), nil
}

type ChartInput struct {
	Year      int    `json:"year"`
	Month     int    `json:"month"`
	Day       int    `json:"day"`
	Hour      int    `json:"hour"`
	Gender    string `json:"gender"`
	LeapMonth string `json:"leapMonth"`
}

// ComputeJSON returns the canonical chart JSON from the frozen bundle.
// The caller must already have normalized the civil clock. Hour is a 0–11 branch index.
func (p *Pool) ComputeJSON(ctx context.Context, in ChartInput) (string, error) {
	if in.Hour < 0 || in.Hour > 11 {
		return "", fmt.Errorf("hour must be a branch index 0..11")
	}
	raw, err := p.callJSON(ctx, "computeChartJSON", map[string]any{
		"year": in.Year, "month": in.Month, "day": in.Day,
		"hour": in.Hour, "gender": in.Gender, "leapMonth": in.LeapMonth,
	})
	if err != nil {
		return "", err
	}
	if !json.Valid([]byte(raw)) {
		return "", fmt.Errorf("chart engine returned non-json")
	}
	return raw, nil
}

func (p *Pool) LunarToSolar(year, month, day int, leap bool) (int, int, int, error) {
	raw, err := p.callJSON(context.Background(), "lunarToSolarJSON", year, month, day, leap)
	if err != nil {
		return 0, 0, 0, err
	}
	if raw == "null" || raw == "" {
		return 0, 0, 0, fmt.Errorf("lunar date does not exist")
	}
	var out struct {
		Year  int `json:"year"`
		Month int `json:"month"`
		Day   int `json:"day"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return 0, 0, 0, err
	}
	if out.Year == 0 {
		return 0, 0, 0, fmt.Errorf("lunar date does not exist")
	}
	return out.Year, out.Month, out.Day, nil
}

func EngineVersion() string { return version.EngineName }

func BundleJS() ([]byte, error) { return engineFS.ReadFile("chart-engine.js") }
