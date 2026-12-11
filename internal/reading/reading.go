// Package reading is the one value an input sends and Home draws.
// A nil field was not in this update.
package reading

import "time"

// Update is one reading. Outlet is the eWeLink channel; zero is the
// first channel and every Victron tile.
type Update struct {
	ID      string
	Outlet  int
	Power   *Power
	Switch  *bool
	Level   *Level
	Climate *Climate
	Alarm   *Alarm
	Battery *Battery
	// Cloud is when a cloud snapshot was taken. The zero time means this
	// update did not come from the cloud. Apply drops a cloud update when
	// the device has been heard on the LAN since Cloud, so that snapshot
	// cannot overwrite the newer advertisement.
	Cloud time.Time
}

// Power is watts, volts, and amps. A nil pointer is an absent quantity.
// A nil Power on Update means this update does not include power.
// A non-nil Power with nil watts is a reading that is not available.
type Power struct {
	Watts *float64
	Volts *float64
	Amps  *float64
}

// Level is a bulb. Brightness is 1 to 100. Warmth is 0 warm to 100 cool.
type Level struct {
	Brightness *int
	Warmth     *int
}

// Climate is a probe. Celsius and relative humidity are separate tiles.
type Climate struct {
	Celsius  *float64
	Humidity *float64
}

// Alarm is the register value: 0 ok, 1 warning, 2 alarm.
// A nil Alarm on Update means the alarm is unknown.
type Alarm int

const (
	AlarmOK Alarm = iota
	AlarmWarning
	AlarmCritical
)

// Battery is the house battery. Percent is 0 to 100.
// State is 0 idle, 1 charging, 2 discharging.
type Battery struct {
	Percent *int
	State   *int
}

// Stable ids for the GX tiles. Home and the poll both use these.
const (
	IDSolar    = "victron/solar"
	IDHouse    = "victron/house"
	IDBattery  = "victron/battery"
	IDGrid     = "victron/grid"
	IDOverload = "victron/overload"
)
