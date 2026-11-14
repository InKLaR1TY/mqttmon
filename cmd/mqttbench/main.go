// Command mqttbench measures an MQTT broker: end-to-end delivery latency,
// throughput and the number of concurrent connections it sustains. It works
// with any MQTT 3.1.1 broker, so mqttmon and Eclipse Mosquitto are measured
// with exactly the same client code.
//
// Latency is measured inside one process: the publisher writes the
// *scheduled* send time into the payload and the subscriber subtracts it
// from its receive time. Both are read from Go's monotonic clock (offsets
// from one base instant), so wall-clock adjustments during a run (NTP, VM
// clock sync) cannot distort the result. Using the scheduled rather than the
// actual send time avoids "coordinated omission": if the publisher is held
// back by a slow broker, that delay counts as latency too.
package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/mqttclient"
	"github.com/InKLaR1TY/mqttmon/internal/packets"
)

type params struct {
	Addr     string        `json:"addr"`
	Mode     string        `json:"mode"`
	Pubs     int           `json:"pubs"`
	Subs     int           `json:"subs"`
	Rate     float64       `json:"rate_per_pub"`
	Duration time.Duration `json:"duration_ns"`
	Warmup   time.Duration `json:"warmup_ns"`
	QoS      int           `json:"qos"`
	Size     int           `json:"size"`
	Conns    int           `json:"conns"`
	Parallel int           `json:"parallel"`
	Prefix   string        `json:"prefix"`
	Username string        `json:"-"`
	Password string        `json:"-"`
	Inflight int           `json:"inflight"`
}

type latencyStats struct {
	Samples int     `json:"samples"`
	MinMs   float64 `json:"min_ms"`
	AvgMs   float64 `json:"avg_ms"`
	P50Ms   float64 `json:"p50_ms"`
	P90Ms   float64 `json:"p90_ms"`
	P99Ms   float64 `json:"p99_ms"`
	P999Ms  float64 `json:"p999_ms"`
	MaxMs   float64 `json:"max_ms"`
}

type result struct {
	Params            params        `json:"params"`
	Published         uint64        `json:"published"`
	Expected          uint64        `json:"expected_deliveries"`
	Received          uint64        `json:"received"`
	LossPct           float64       `json:"loss_pct"`
	Duplicates        uint64        `json:"duplicates"`
	PublishRate       float64       `json:"publish_rate"`
	DeliveryRate      float64       `json:"delivery_rate"`
	Latency           *latencyStats `json:"latency,omitempty"`
	ConnectOK         int           `json:"connect_ok,omitempty"`
	ConnectFailed     int           `json:"connect_failed,omitempty"`
	ConnectLatency    *latencyStats `json:"connect_latency,omitempty"`
	ConnectionsStable int           `json:"connections_alive_at_end,omitempty"`
	Errors            []string      `json:"errors,omitempty"`
}

func main() {
	var p params
	flag.StringVar(&p.Addr, "addr", "localhost:1883", "broker address")
	flag.StringVar(&p.Mode, "mode", "pubsub", "pubsub or conns")
	flag.IntVar(&p.Pubs, "pubs", 10, "publishers")
	flag.IntVar(&p.Subs, "subs", 10, "subscribers (each subscribes to <prefix>/#)")
	flag.Float64Var(&p.Rate, "rate", 100, "messages per second per publisher, 0 = as fast as possible")
	flag.DurationVar(&p.Duration, "duration", 30*time.Second, "measurement duration")
	flag.DurationVar(&p.Warmup, "warmup", 3*time.Second, "warm-up excluded from statistics")
	flag.IntVar(&p.QoS, "qos", 0, "QoS of publications and subscriptions (0 or 1)")
	flag.IntVar(&p.Size, "size", 64, "payload size, bytes (min 24)")
	flag.IntVar(&p.Conns, "conns", 1000, "connections for -mode conns")
	flag.IntVar(&p.Parallel, "parallel", 100, "concurrent connection attempts")
	flag.StringVar(&p.Prefix, "prefix", "bench", "topic prefix")
	flag.StringVar(&p.Username, "username", "", "username")
	flag.StringVar(&p.Password, "password", "", "password")
	flag.IntVar(&p.Inflight, "inflight", 64, "QoS 1 publish window per publisher")
	flag.Parse()
	if p.Size < 24 {
		p.Size = 24
	}
	var res *result
	switch p.Mode {
	case "pubsub":
		res = runPubSub(p)
	case "conns":
		res = runConns(p)
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", p.Mode)
		os.Exit(2)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}

func opts(p params, id string) mqttclient.Options {
	return mqttclient.Options{Addr: p.Addr, ClientID: id, Username: p.Username, Password: p.Password,
		CleanSession: true, KeepAlive: 60, Inflight: p.Inflight, Timeout: 30 * time.Second}
}

// collector keeps latency samples (microseconds) from one subscriber.
type collector struct {
	mu       sync.Mutex
	samples  []int64
	received atomic.Uint64
	seen     map[uint64]struct{} // for duplicate detection (QoS 1 may redeliver)
	dups     atomic.Uint64
}

// base is the reference instant for monotonic timestamps in payloads.
var base = time.Now()

// mono returns the monotonic offset of t from base in nanoseconds.
func mono(t time.Time) int64 { return int64(t.Sub(base)) }

func runPubSub(p params) *result {
	res := &result{Params: p}
	start := time.Now()
	measureFrom := start.Add(p.Warmup).Add(2 * time.Second) // connections are set up during the first 2 s
	measureTo := measureFrom.Add(p.Duration)
	fromNs, toNs := mono(measureFrom), mono(measureTo)

	collectors := make([]*collector, p.Subs)
	subs := make([]*mqttclient.Client, p.Subs)
	for i := range collectors {
		col := &collector{seen: make(map[uint64]struct{}, 1<<16)}
		collectors[i] = col
		o := opts(p, fmt.Sprintf("bench-sub-%d", i))
		o.OnMessage = func(m *packets.Publish) {
			now := mono(time.Now())
			if len(m.Payload) < 24 {
				return
			}
			sched := int64(binary.BigEndian.Uint64(m.Payload[0:8]))
			key := binary.BigEndian.Uint64(m.Payload[8:16])<<32 | binary.BigEndian.Uint64(m.Payload[16:24])
			if sched < fromNs || sched >= toNs {
				return
			}
			col.mu.Lock()
			if _, dup := col.seen[key]; dup {
				col.mu.Unlock()
				col.dups.Add(1)
				return
			}
			col.seen[key] = struct{}{}
			if len(col.samples) < 2_000_000 {
				col.samples = append(col.samples, (now-sched)/1000)
			}
			col.mu.Unlock()
			col.received.Add(1)
		}
		c, err := mqttclient.Connect(o)
		if err != nil {
			res.Errors = append(res.Errors, "subscriber connect: "+err.Error())
			return res
		}
		if _, err := c.Subscribe(packets.Subscription{Filter: p.Prefix + "/#", QoS: byte(p.QoS)}); err != nil {
			res.Errors = append(res.Errors, "subscribe: "+err.Error())
			return res
		}
		subs[i] = c
	}
	defer func() {
		for _, c := range subs {
			if c != nil {
				c.Disconnect()
			}
		}
	}()

	var published atomic.Uint64 // within the measurement window
	var errMu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < p.Pubs; i++ {
		c, err := mqttclient.Connect(opts(p, fmt.Sprintf("bench-pub-%d", i)))
		if err != nil {
			res.Errors = append(res.Errors, "publisher connect: "+err.Error())
			return res
		}
		wg.Add(1)
		go func(i int, c *mqttclient.Client) {
			defer wg.Done()
			defer c.Disconnect()
			topic := fmt.Sprintf("%s/%d", p.Prefix, i)
			var interval time.Duration
			if p.Rate > 0 {
				interval = time.Duration(float64(time.Second) / p.Rate)
			}
			// Wait until all clients are up, then publish until the end of
			// the measurement window.
			next := start.Add(2 * time.Second)
			time.Sleep(time.Until(next))
			var seq uint64
			for {
				now := time.Now()
				sched := now
				if interval > 0 {
					if d := next.Sub(now); d > 0 {
						time.Sleep(d)
					}
					sched = next
					next = next.Add(interval)
				}
				if !sched.Before(measureTo) {
					return
				}
				seq++
				payload := make([]byte, p.Size)
				binary.BigEndian.PutUint64(payload[0:8], uint64(mono(sched)))
				binary.BigEndian.PutUint64(payload[8:16], uint64(i))
				binary.BigEndian.PutUint64(payload[16:24], seq)
				var err error
				if p.QoS == 0 {
					err = c.Publish(topic, payload, 0, false)
				} else {
					err = c.PublishAsync(topic, payload, nil)
				}
				if err != nil {
					errMu.Lock()
					res.Errors = append(res.Errors, fmt.Sprintf("publisher %d: %v", i, err))
					errMu.Unlock()
					return
				}
				if !sched.Before(measureFrom) {
					published.Add(1)
				}
			}
		}(i, c)
	}
	wg.Wait()
	// Let in-flight deliveries arrive.
	drainUntil := time.Now().Add(5 * time.Second)
	expected := published.Load() * uint64(p.Subs)
	for time.Now().Before(drainUntil) {
		var got uint64
		for _, col := range collectors {
			got += col.received.Load()
		}
		if got >= expected {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	var all []int64
	for _, col := range collectors {
		col.mu.Lock()
		all = append(all, col.samples...)
		col.mu.Unlock()
		res.Received += col.received.Load()
		res.Duplicates += col.dups.Load()
	}
	res.Published = published.Load()
	res.Expected = expected
	if expected > 0 {
		res.LossPct = 100 * (1 - float64(res.Received)/float64(expected))
		if res.LossPct < 0 {
			res.LossPct = 0
		}
	}
	secs := p.Duration.Seconds()
	res.PublishRate = float64(res.Published) / secs
	res.DeliveryRate = float64(res.Received) / secs
	res.Latency = stats(all)
	fmt.Fprintf(os.Stderr, "published %d (%.0f/s), delivered %d of %d (%.0f/s), loss %.3f%%, latency p50 %.2f ms p99 %.2f ms\n",
		res.Published, res.PublishRate, res.Received, res.Expected, res.DeliveryRate, res.LossPct, res.Latency.P50Ms, res.Latency.P99Ms)
	return res
}

func runConns(p params) *result {
	res := &result{Params: p}
	clients := make([]*mqttclient.Client, p.Conns)
	lat := make([]int64, 0, p.Conns)
	var mu sync.Mutex
	sem := make(chan struct{}, p.Parallel)
	var wg sync.WaitGroup
	for i := 0; i < p.Conns; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			t0 := time.Now()
			c, err := mqttclient.Connect(opts(p, fmt.Sprintf("bench-conn-%d", i)))
			d := time.Since(t0)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				res.ConnectFailed++
				if len(res.Errors) < 10 {
					res.Errors = append(res.Errors, err.Error())
				}
				return
			}
			res.ConnectOK++
			lat = append(lat, d.Microseconds())
			clients[i] = c
		}(i)
	}
	wg.Wait()
	fmt.Fprintf(os.Stderr, "connected %d, failed %d; holding for %v\n", res.ConnectOK, res.ConnectFailed, p.Duration)
	time.Sleep(p.Duration)
	for _, c := range clients {
		if c == nil {
			continue
		}
		select {
		case <-c.Done():
		default:
			res.ConnectionsStable++
		}
	}
	res.ConnectLatency = stats(lat)
	var wg2 sync.WaitGroup
	for _, c := range clients {
		if c != nil {
			wg2.Add(1)
			go func(c *mqttclient.Client) { defer wg2.Done(); c.Disconnect() }(c)
		}
	}
	wg2.Wait()
	fmt.Fprintf(os.Stderr, "alive at end %d; connect p50 %.2f ms p99 %.2f ms\n", res.ConnectionsStable, res.ConnectLatency.P50Ms, res.ConnectLatency.P99Ms)
	return res
}

// stats computes percentiles (nearest-rank) of microsecond samples.
func stats(us []int64) *latencyStats {
	s := &latencyStats{Samples: len(us)}
	if len(us) == 0 {
		return s
	}
	sort.Slice(us, func(i, j int) bool { return us[i] < us[j] })
	var sum float64
	for _, v := range us {
		sum += float64(v)
	}
	pct := func(q float64) float64 {
		idx := int(math.Ceil(q*float64(len(us)))) - 1
		if idx < 0 {
			idx = 0
		}
		return float64(us[idx]) / 1000
	}
	s.MinMs = float64(us[0]) / 1000
	s.AvgMs = sum / float64(len(us)) / 1000
	s.P50Ms = pct(0.50)
	s.P90Ms = pct(0.90)
	s.P99Ms = pct(0.99)
	s.P999Ms = pct(0.999)
	s.MaxMs = float64(us[len(us)-1]) / 1000
	return s
}
