package beszel

import (
	"fmt"
	"time"
)

// Time formats used by PocketBase for record timestamps.
const (
	pbTimeLayout = "2006-01-02 15:04:05.000Z"
)

// pbTimeLayouts lists the timestamp layouts a hub may answer with.
var pbTimeLayouts = []string{
	pbTimeLayout,
	"2006-01-02 15:04:05Z",
	"2006-01-02 15:04:05.000",
	"2006-01-02 15:04:05",
}

// System is one monitored host in the hub.
type System struct {
	ID     string
	Name   string
	Status string
	Info   Info
}

// Info is the short status summary a system reports.
type Info struct {
	CPU     float64
	MemPct  float64
	DiskPct float64
	Uptime  int64
	Version string
	Load    [3]float64
}

// StatRecord is one system_stats row.
type StatRecord struct {
	SystemID string
	Created  time.Time
	S        SystemStats
}

// SystemStats is the metric set of one system_stats row.
type SystemStats struct {
	CPU        float64
	MemGB      float64
	MemUsedGB  float64
	MemPct     float64
	MemBuffGB  float64
	ZFSArcGB   float64
	SwapGB     float64
	SwapUsedGB float64
	DiskGB     float64
	DiskUsedGB float64
	DiskPct    float64
	DiskIO     [2]float64
	Net        [2]float64
	Temps      map[string]float64
	GPU        map[string]GPU
	Load       [3]float64
	Ifaces     map[string][4]float64
	Pools      map[string]Pool
}

// GPU is one graphics card of a system.
type GPU struct {
	Name     string
	MemUsed  float64
	MemTotal float64
	Util     float64
	Power    float64
}

// Pool is one ZFS pool of a system.
type Pool struct {
	Health string
}

// ContainerRecord is one container_stats row.
type ContainerRecord struct {
	SystemID   string
	Created    time.Time
	Containers []Container
}

// Container is one container of a container_stats row.
type Container struct {
	Name  string
	CPU   float64
	MemMB float64
	Net   [2]float64
}

// Alert is a configured monitor.
type Alert struct {
	ID        string
	SystemID  string
	Name      string
	Min       float64
	Value     float64
	Triggered bool
}

// AlertEvent is one alerts_history row.
type AlertEvent struct {
	SystemID string
	Name     string
	Value    float64
	Created  time.Time
	Resolved *time.Time
}

// rawSystem is the wire form of a systems row.
type rawSystem struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Status string  `json:"status"`
	Info   rawInfo `json:"info"`
}

type rawInfo struct {
	CPU     float64    `json:"cpu"`
	MemPct  float64    `json:"mp"`
	DiskPct float64    `json:"dp"`
	Uptime  int64      `json:"u"`
	Version string     `json:"v"`
	Load    [3]float64 `json:"la"`
}

func (r rawSystem) system() System {
	return System{
		ID:     r.ID,
		Name:   r.Name,
		Status: r.Status,
		Info: Info{
			CPU:     r.Info.CPU,
			MemPct:  r.Info.MemPct,
			DiskPct: r.Info.DiskPct,
			Uptime:  r.Info.Uptime,
			Version: r.Info.Version,
			Load:    r.Info.Load,
		},
	}
}

// rawStatRecord is the wire form of a system_stats row.
type rawStatRecord struct {
	System  string   `json:"system"`
	Created string   `json:"created"`
	Stats   rawStats `json:"stats"`
}

type rawStats struct {
	CPU        float64               `json:"cpu"`
	MemGB      float64               `json:"m"`
	MemUsedGB  float64               `json:"mu"`
	MemPct     float64               `json:"mp"`
	MemBuffGB  float64               `json:"mb"`
	ZFSArcGB   float64               `json:"mz"`
	SwapGB     float64               `json:"s"`
	SwapUsedGB float64               `json:"su"`
	DiskGB     float64               `json:"d"`
	DiskUsedGB float64               `json:"du"`
	DiskPct    float64               `json:"dp"`
	DiskIO     [2]float64            `json:"dio"`
	Net        [2]float64            `json:"b"`
	Temps      map[string]float64    `json:"t"`
	GPU        map[string]rawGPU     `json:"g"`
	Load       [3]float64            `json:"la"`
	Ifaces     map[string][4]float64 `json:"ni"`
	Pools      map[string]rawPool    `json:"z"`
}

type rawGPU struct {
	Name     string  `json:"n"`
	MemUsed  float64 `json:"mu"`
	MemTotal float64 `json:"mt"`
	Util     float64 `json:"u"`
	Power    float64 `json:"p"`
}

type rawPool struct {
	Health string `json:"h"`
}

func (r rawStatRecord) record() (StatRecord, error) {
	created, err := parsePBTime(r.Created)
	if err != nil {
		return StatRecord{}, fmt.Errorf("beszel: stat record %q: %w", r.System, err)
	}
	return StatRecord{
		SystemID: r.System,
		Created:  created,
		S:        r.Stats.stats(),
	}, nil
}

func (r rawStats) stats() SystemStats {
	s := SystemStats{
		CPU:        r.CPU,
		MemGB:      r.MemGB,
		MemUsedGB:  r.MemUsedGB,
		MemPct:     r.MemPct,
		MemBuffGB:  r.MemBuffGB,
		ZFSArcGB:   r.ZFSArcGB,
		SwapGB:     r.SwapGB,
		SwapUsedGB: r.SwapUsedGB,
		DiskGB:     r.DiskGB,
		DiskUsedGB: r.DiskUsedGB,
		DiskPct:    r.DiskPct,
		DiskIO:     r.DiskIO,
		Net:        r.Net,
		Load:       r.Load,
	}
	if r.Temps != nil {
		s.Temps = r.Temps
	}
	if r.GPU != nil {
		s.GPU = make(map[string]GPU, len(r.GPU))
		for k, g := range r.GPU {
			s.GPU[k] = GPU{
				Name:     g.Name,
				MemUsed:  g.MemUsed,
				MemTotal: g.MemTotal,
				Util:     g.Util,
				Power:    g.Power,
			}
		}
	}
	if r.Ifaces != nil {
		s.Ifaces = r.Ifaces
	}
	if r.Pools != nil {
		s.Pools = make(map[string]Pool, len(r.Pools))
		for k, p := range r.Pools {
			s.Pools[k] = Pool{Health: p.Health}
		}
	}
	return s
}

// rawContainerRecord is the wire form of a container_stats row.
type rawContainerRecord struct {
	System  string         `json:"system"`
	Created string         `json:"created"`
	Stats   []rawContainer `json:"stats"`
}

type rawContainer struct {
	Name  string     `json:"n"`
	CPU   float64    `json:"c"`
	MemMB float64    `json:"m"`
	Net   [2]float64 `json:"b"`
}

func (r rawContainerRecord) record() (ContainerRecord, error) {
	created, err := parsePBTime(r.Created)
	if err != nil {
		return ContainerRecord{}, fmt.Errorf("beszel: container record %q: %w", r.System, err)
	}
	out := ContainerRecord{SystemID: r.System, Created: created}
	for _, c := range r.Stats {
		out.Containers = append(out.Containers, Container{
			Name:  c.Name,
			CPU:   c.CPU,
			MemMB: c.MemMB,
			Net:   c.Net,
		})
	}
	return out, nil
}

// rawAlert is the wire form of an alerts row.
type rawAlert struct {
	ID        string  `json:"id"`
	System    string  `json:"system"`
	Name      string  `json:"name"`
	Min       float64 `json:"min"`
	Value     float64 `json:"value"`
	Triggered bool    `json:"triggered"`
}

// rawAlertEvent is the wire form of an alerts_history row.
type rawAlertEvent struct {
	System   string  `json:"system"`
	Name     string  `json:"name"`
	Value    float64 `json:"value"`
	Created  string  `json:"created"`
	Resolved string  `json:"resolved"`
}

func (r rawAlertEvent) event() (AlertEvent, error) {
	created, err := parsePBTime(r.Created)
	if err != nil {
		return AlertEvent{}, fmt.Errorf("beszel: alert event %q: %w", r.Name, err)
	}
	out := AlertEvent{
		SystemID: r.System,
		Name:     r.Name,
		Value:    r.Value,
		Created:  created,
	}
	if r.Resolved != "" {
		resolved, err := parsePBTime(r.Resolved)
		if err != nil {
			return AlertEvent{}, fmt.Errorf("beszel: alert event %q resolution: %w", r.Name, err)
		}
		out.Resolved = &resolved
	}
	return out, nil
}

// parsePBTime reads a PocketBase timestamp as UTC.
func parsePBTime(s string) (time.Time, error) {
	var err error
	for _, layout := range pbTimeLayouts {
		var t time.Time
		t, err = time.Parse(layout, s)
		if err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("parse time %q: %w", s, err)
}
