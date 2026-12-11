package victron

import (
	"context"
	"fmt"
	"os"
	"time"

	"keep/internal/reading"
)

// Poll reads the GX until ctx ends and sends one Update per tile.
// Three reads in a row with no watts blank the watt tiles once and
// leave the overload tile as it was. A refused dial is not one of
// those reads. An alarm-unit exception that still delivered watts
// is not one either: that read counts as watts.
func Poll(ctx context.Context, addr string, out chan<- reading.Update) {
	if addr == "" {
		addr = Addr
	}
	var (
		client *Client
		fails  int
		down   bool
		seen   bool
	)
	defer func() {
		if client != nil {
			_ = client.Close()
		}
	}()
	for {
		if ctx.Err() != nil {
			return
		}
		if client == nil {
			c, err := Dial(ctx, addr)
			if err != nil {
				if !down {
					down = true
					fmt.Fprintf(os.Stderr, "victron: %v\n", err)
				}
				if !sleep(ctx, time.Second) {
					return
				}
				continue
			}
			client = c
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		snap, err := Read(rctx, client)
		cancel()
		watts := snap.SolarOK || snap.HouseOK || snap.BatteryOK || snap.GridOK
		if watts {
			if !emit(ctx, out, readingsOf(snap)) {
				return
			}
			fails = 0
			if !seen {
				seen = true
				fmt.Printf("victron solar %.0f W, house %.0f W, grid %.0f W, battery %.0f W", snap.SolarW, snap.HouseW, snap.GridW, snap.BatteryW)
				if snap.SocOK {
					fmt.Printf(", %d%%", snap.Soc)
				}
				fmt.Println()
				// The first watts line is the banner only. Clear down when
				// this read is clean so the next outage can be logged, and
				// leave it set when the alarm read still failed: clearing
				// it here would log that outage again every second.
				if err == nil {
					down = false
				}
			} else if err == nil && down {
				down = false
				fmt.Fprintln(os.Stderr, "victron: reading again")
			}
		} else {
			fails++
			if fails == 3 && !emit(ctx, out, blankWatts()) {
				return
			}
		}
		if err != nil {
			_ = client.Close()
			client = nil
			if !down {
				down = true
				fmt.Fprintf(os.Stderr, "victron: %v\n", err)
			}
			if !sleep(ctx, time.Second) {
				return
			}
			continue
		}
		if !sleep(ctx, time.Second) {
			return
		}
	}
}

func emit(ctx context.Context, out chan<- reading.Update, batch []reading.Update) bool {
	for _, u := range batch {
		select {
		case <-ctx.Done():
			return false
		case out <- u:
		}
	}
	return true
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
