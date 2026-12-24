package battery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadSysfsEnergy(t *testing.T) {
	in, err := ReadSysfs(filepath.Join("testdata", "sysfs", "energy"))
	if err != nil {
		t.Fatal(err)
	}
	want := &Info{
		Percent:            69,
		State:              Discharging,
		PowerSource:        BatteryPower,
		TimeRemainingMin:   ptr(303),
		CycleCount:         ptr(213),
		DesignCapacityMAh:  ptr(4922),
		MaxCapacityMAh:     ptr(4315),
		CurrentCapacityMAh: ptr(2978),
		HealthPercent:      ptr(87.7),
		VoltageV:           ptr(12.201),
		AmperageMA:         ptr(-559),
		Watts:              ptr(-6.82),
	}
	assertInfo(t, in, want)
}

func TestReadSysfsCharge(t *testing.T) {
	// Batteries that report charge_* (µAh) and current_now (µA) instead of
	// energy_* and power_now, as many Dell and HP laptops do.
	in, err := ReadSysfs(filepath.Join("testdata", "sysfs", "charge"))
	if err != nil {
		t.Fatal(err)
	}
	want := &Info{
		Percent:            57,
		State:              Charging,
		PowerSource:        AC,
		TimeToFullMin:      ptr(99),
		CycleCount:         ptr(57),
		DesignCapacityMAh:  ptr(6874),
		MaxCapacityMAh:     ptr(6530),
		CurrentCapacityMAh: ptr(3721),
		HealthPercent:      ptr(95.0),
		TemperatureC:       ptr(31.6),
		VoltageV:           ptr(8.314),
		AmperageMA:         ptr(1702),
		Watts:              ptr(14.15),
		Condition:          ptr("Good"),
	}
	assertInfo(t, in, want)
}

func TestReadSysfsNegativeCurrent(t *testing.T) {
	// Some drivers report current_now as negative while discharging.
	dir := t.TempDir()
	for name, v := range map[string]string{
		"type":        "Battery",
		"status":      "Discharging",
		"charge_now":  "3721000",
		"charge_full": "6530000",
		"current_now": "-1702000",
		"voltage_now": "7912000",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in, err := ReadSysfs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if in.Percent != 57 {
		t.Errorf("percent = %d, want 57 (from charge_now/charge_full)", in.Percent)
	}
	if !equalPtr(in.AmperageMA, ptr(-1702)) || !equalPtr(in.TimeRemainingMin, ptr(131)) || !equalPtr(in.Watts, ptr(-13.47)) {
		t.Errorf("amperage=%s remaining=%s watts=%s", fmtPtr(in.AmperageMA), fmtPtr(in.TimeRemainingMin), fmtPtr(in.Watts))
	}
	if in.DesignCapacityMAh != nil || in.HealthPercent != nil {
		t.Errorf("design=%s health=%s, want nil", fmtPtr(in.DesignCapacityMAh), fmtPtr(in.HealthPercent))
	}
}

func TestReadSysfsZeroDesignVoltage(t *testing.T) {
	// voltage_min_design of 0 must not wipe out mAh. 10 V and 10 Wh is 1000 mAh.
	dir := t.TempDir()
	for name, v := range map[string]string{
		"type":               "Battery",
		"status":             "Discharging",
		"capacity":           "50",
		"energy_now":         "10000000",
		"energy_full":        "20000000",
		"energy_full_design": "25000000",
		"voltage_min_design": "0",
		"voltage_now":        "10000000",
		"power_now":          "5000000",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in, err := ReadSysfs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !equalPtr(in.CurrentCapacityMAh, ptr(1000)) || !equalPtr(in.MaxCapacityMAh, ptr(2000)) || !equalPtr(in.DesignCapacityMAh, ptr(2500)) {
		t.Errorf("mAh current=%s max=%s design=%s, want 1000, 2000, 2500",
			fmtPtr(in.CurrentCapacityMAh), fmtPtr(in.MaxCapacityMAh), fmtPtr(in.DesignCapacityMAh))
	}
	if !equalPtr(in.VoltageV, ptr(10.0)) || !equalPtr(in.HealthPercent, ptr(80.0)) {
		t.Errorf("voltage=%s health=%s, want 10 and 80", fmtPtr(in.VoltageV), fmtPtr(in.HealthPercent))
	}
}

func TestReadSysfsRateFallback(t *testing.T) {
	// Energy batteries are normally paired with power_now, charge batteries
	// with current_now. A driver that publishes only the other rate file
	// still has enough, with voltage, to report watts and a time estimate.
	t.Run("energy from current", func(t *testing.T) {
		dir := t.TempDir()
		writeSupply(t, dir, "BAT0", map[string]string{
			"type": "Battery", "status": "Discharging", "present": "1",
			"capacity": "72", "energy_now": "36000000", "energy_full": "50000000",
			"voltage_now": "12000000", "current_now": "-1702000",
		})
		in, err := ReadSysfs(dir)
		if err != nil {
			t.Fatal(err)
		}
		if in.Percent != 72 || in.State != Discharging {
			t.Fatalf("got %d%% %s", in.Percent, in.State)
		}
		if !equalPtr(in.Watts, ptr(-20.42)) || !equalPtr(in.AmperageMA, ptr(-1702)) || !equalPtr(in.TimeRemainingMin, ptr(106)) {
			t.Errorf("watts=%s amperage=%s remaining=%s", fmtPtr(in.Watts), fmtPtr(in.AmperageMA), fmtPtr(in.TimeRemainingMin))
		}
		if in.TimeToFullMin != nil {
			t.Errorf("time to full = %d, want nil", *in.TimeToFullMin)
		}
	})

	t.Run("charge from power", func(t *testing.T) {
		dir := t.TempDir()
		writeSupply(t, dir, "BAT0", map[string]string{
			"type": "Battery", "status": "Charging", "present": "1",
			"capacity": "50", "charge_now": "5000000", "charge_full": "10000000",
			"voltage_now": "10000000", "power_now": "10000000",
		})
		in, err := ReadSysfs(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !equalPtr(in.Watts, ptr(10.0)) || !equalPtr(in.AmperageMA, ptr(1000)) || !equalPtr(in.TimeToFullMin, ptr(300)) {
			t.Errorf("watts=%s amperage=%s to_full=%s", fmtPtr(in.Watts), fmtPtr(in.AmperageMA), fmtPtr(in.TimeToFullMin))
		}
		if in.TimeRemainingMin != nil {
			t.Errorf("time remaining = %d, want nil", *in.TimeRemainingMin)
		}
	})

	// A zero power_now is a real reading (the driver is briefly reporting
	// no draw). current_now must not replace it.
	t.Run("zero power stays", func(t *testing.T) {
		dir := t.TempDir()
		writeSupply(t, dir, "BAT0", map[string]string{
			"type": "Battery", "status": "Discharging", "present": "1",
			"capacity": "50", "energy_now": "36000000", "energy_full": "50000000",
			"voltage_now": "12000000", "power_now": "0", "current_now": "2000000",
		})
		in, err := ReadSysfs(dir)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := json.Marshal(in.Watts); string(b) != "0" {
			t.Errorf("watts = %s, want 0", b)
		}
		if !equalPtr(in.AmperageMA, ptr(0)) || in.TimeRemainingMin != nil {
			t.Errorf("amperage=%s remaining=%s, want 0 and nil", fmtPtr(in.AmperageMA), fmtPtr(in.TimeRemainingMin))
		}
	})
}

func TestReadSysfsNoDraw(t *testing.T) {
	// Drivers briefly report a zero rate while discharging; watts must come
	// out as 0, not -0.
	for _, files := range []map[string]string{
		{"energy_now": "34000000", "energy_full": "50000000", "power_now": "0"},
		{"energy_now": "34000000", "energy_full": "50000000", "power_now": "3000"},
		{"charge_now": "3721000", "charge_full": "6530000", "current_now": "0"},
	} {
		dir := t.TempDir()
		files["type"] = "Battery"
		files["status"] = "Discharging"
		files["voltage_now"] = "12201000"
		for name, v := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		in, err := ReadSysfs(dir)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := json.Marshal(in.Watts); string(b) != "0" {
			t.Errorf("%v: watts = %s, want 0", files, b)
		}
	}
}

func TestReadSysfsBatteryDir(t *testing.T) {
	// BATTERY_DIR may point straight at the battery. The sibling AC
	// adapter is offline, so the source is battery either way.
	in, err := ReadSysfs(filepath.Join("testdata", "sysfs", "energy", "BAT0"))
	if err != nil {
		t.Fatal(err)
	}
	if in.Percent != 69 || in.State != Discharging {
		t.Errorf("got %d%% %s", in.Percent, in.State)
	}
	if in.PowerSource != BatteryPower {
		t.Errorf("power source = %q, want battery", in.PowerSource)
	}
}

func TestReadSysfsBatteryDirUsesSiblingCharger(t *testing.T) {
	// Pointing at the battery must not hide a charger next to it.
	// Discharging while plugged in is on AC; charging with the adapter
	// offline is on battery. Guessing from status gets both wrong.
	dir := t.TempDir()
	writeSupply(t, dir, "BAT0", map[string]string{
		"type": "Battery", "status": "Discharging", "capacity": "40", "present": "1",
	})
	writeSupply(t, dir, "ADP1", map[string]string{
		"type": "Mains", "online": "1",
	})
	bat := filepath.Join(dir, "BAT0")
	in, err := ReadSysfs(bat)
	if err != nil {
		t.Fatal(err)
	}
	if in.PowerSource != AC || in.State != Discharging {
		t.Errorf("plugged in: source = %q, state = %q; want ac, discharging", in.PowerSource, in.State)
	}
	// A trailing slash still names the same battery directory.
	in, err = ReadSysfs(bat + string(os.PathSeparator))
	if err != nil {
		t.Fatal(err)
	}
	if in.PowerSource != AC {
		t.Errorf("trailing slash: source = %q, want ac", in.PowerSource)
	}

	writeSupply(t, dir, "BAT0", map[string]string{
		"type": "Battery", "status": "Charging", "capacity": "40", "present": "1",
	})
	writeSupply(t, dir, "ADP1", map[string]string{
		"type": "Mains", "online": "0",
	})
	in, err = ReadSysfs(bat)
	if err != nil {
		t.Fatal(err)
	}
	if in.PowerSource != BatteryPower || in.State != Charging {
		t.Errorf("unplugged: source = %q, state = %q; want battery, charging", in.PowerSource, in.State)
	}

	// A copied battery with no sibling charger still infers from status.
	alone := t.TempDir()
	writeSupply(t, alone, "BAT0", map[string]string{
		"type": "Battery", "status": "Discharging", "capacity": "40", "present": "1",
	})
	in, err = ReadSysfs(filepath.Join(alone, "BAT0"))
	if err != nil {
		t.Fatal(err)
	}
	if in.PowerSource != BatteryPower {
		t.Errorf("no sibling charger: source = %q, want battery", in.PowerSource)
	}
}

func writeSupply(t *testing.T, root, name string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadSysfsChargerTypes(t *testing.T) {
	// Types other than Mains/USB/USB_C/USB_PD still publish online, and a
	// battery can be Discharging or Full while that flag is what decides
	// the source. A supply with no online file is not a charger.
	tests := []struct {
		name   string
		kind   string
		online string // empty: do not create the file
		status string
		source PowerSource
		state  State
	}{
		{"usb-pd-drp online", "USB_PD_DRP", "1", "Discharging", AC, Discharging},
		{"usb-pd-drp unplugged", "USB_PD_DRP", "0", "Full", BatteryPower, Charged},
		{"wireless online", "Wireless", "1", "Not charging", AC, NotCharging},
		{"ups online", "UPS", "1", "Discharging", AC, Discharging},
		{"brickid online", "BrickID", "1", "Charging", AC, Charging},
		{"usb-dcp unplugged", "USB_DCP", "0", "Full", BatteryPower, Charged},
		{"usb without online", "USB", "", "Charging", AC, Charging},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSupply(t, dir, "BAT0", map[string]string{
				"type": "Battery", "status": tt.status, "capacity": "80", "present": "1",
			})
			port := map[string]string{"type": tt.kind}
			if tt.online != "" {
				port["online"] = tt.online
			}
			writeSupply(t, dir, "port", port)
			in, err := ReadSysfs(dir)
			if err != nil {
				t.Fatal(err)
			}
			if in.PowerSource != tt.source || in.State != tt.state {
				t.Errorf("source = %q, state = %q; want %q, %q", in.PowerSource, in.State, tt.source, tt.state)
			}
		})
	}
}

func TestReadSysfsOnlineModes(t *testing.T) {
	// online is not a boolean. 0 is unplugged; 1, 2 (USB-PD PPS) and 3
	// (USB-PD adjustable voltage) are all plugged in. An unplugged fixed
	// supply must not hide a programmable one that is connected, even when
	// the offline supply sorts first.
	tests := []struct {
		name     string
		supplies map[string]map[string]string
		status   string
		source   PowerSource
		state    State
	}{
		{
			name:   "pps while discharging",
			status: "Discharging",
			supplies: map[string]map[string]string{
				"usb": {"type": "USB", "online": "2"},
			},
			source: AC,
			state:  Discharging,
		},
		{
			name:   "adjustable voltage",
			status: "Discharging",
			supplies: map[string]map[string]string{
				"usb": {"type": "USB_PD", "online": "3"},
			},
			source: AC,
			state:  Discharging,
		},
		{
			name:   "unplugged mains does not hide pps",
			status: "Charging",
			supplies: map[string]map[string]string{
				"AC":  {"type": "Mains", "online": "0"},
				"usb": {"type": "USB", "online": "2"},
			},
			source: AC,
			state:  Charging,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSupply(t, dir, "BAT0", map[string]string{
				"type": "Battery", "status": tt.status, "capacity": "64", "present": "1",
			})
			for name, files := range tt.supplies {
				writeSupply(t, dir, name, files)
			}
			in, err := ReadSysfs(dir)
			if err != nil {
				t.Fatal(err)
			}
			if in.PowerSource != tt.source || in.State != tt.state {
				t.Errorf("source = %q, state = %q; want %q, %q", in.PowerSource, in.State, tt.source, tt.state)
			}
		})
	}
}

func TestReadSysfsEmptyBay(t *testing.T) {
	// An empty bay is present=0 and must not hide the battery in the next slot.
	dir := t.TempDir()
	writeSupply(t, dir, "BAT0", map[string]string{
		"type": "Battery", "status": "Discharging", "capacity": "10", "present": "0",
	})
	writeSupply(t, dir, "BAT1", map[string]string{
		"type": "Battery", "status": "Discharging", "capacity": "64", "present": "1",
	})
	in, err := ReadSysfs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if in.Percent != 64 {
		t.Errorf("percent = %d, want 64 from BAT1", in.Percent)
	}

	only := t.TempDir()
	writeSupply(t, only, "BAT0", map[string]string{
		"type": "Battery", "status": "Full", "capacity": "100", "present": "0",
	})
	if _, err := ReadSysfs(only); !errors.Is(err, ErrNoBattery) {
		t.Errorf("empty bay only: err = %v, want ErrNoBattery", err)
	}
}

func TestReadSysfsCycleCount(t *testing.T) {
	// -1 is ACPI's unknown (0xFFFFFFFF). 0 is a new battery.
	for _, cycles := range []string{"-1", "0", "12"} {
		t.Run("count="+cycles, func(t *testing.T) {
			dir := t.TempDir()
			writeSupply(t, dir, "BAT0", map[string]string{
				"type": "Battery", "status": "Discharging", "capacity": "40",
				"present": "1", "cycle_count": cycles,
			})
			in, err := ReadSysfs(dir)
			if err != nil {
				t.Fatal(err)
			}
			switch cycles {
			case "-1":
				if in.CycleCount != nil {
					t.Errorf("cycle count = %d, want nil", *in.CycleCount)
				}
			case "0":
				if !equalPtr(in.CycleCount, ptr(0)) {
					t.Errorf("cycle count = %s, want 0", fmtPtr(in.CycleCount))
				}
			case "12":
				if !equalPtr(in.CycleCount, ptr(12)) {
					t.Errorf("cycle count = %s, want 12", fmtPtr(in.CycleCount))
				}
			}
		})
	}
}

func TestReadSysfsUnknownStatus(t *testing.T) {
	// "Unknown" is what some firmware reports while a charge threshold holds
	// the pack on AC. On battery it means the pack is in use.
	tests := []struct {
		online string
		state  State
		source PowerSource
	}{
		{"1", NotCharging, AC},
		{"0", Discharging, BatteryPower},
	}
	for _, tt := range tests {
		t.Run("online="+tt.online, func(t *testing.T) {
			dir := t.TempDir()
			writeSupply(t, dir, "BAT0", map[string]string{
				"type": "Battery", "status": "Unknown", "capacity": "80", "present": "1",
			})
			writeSupply(t, dir, "ADP1", map[string]string{
				"type": "Mains", "online": tt.online,
			})
			in, err := ReadSysfs(dir)
			if err != nil {
				t.Fatal(err)
			}
			if in.State != tt.state || in.PowerSource != tt.source || in.Percent != 80 {
				t.Errorf("got %d%% %s on %s, want 80%% %s on %s", in.Percent, in.State, in.PowerSource, tt.state, tt.source)
			}
		})
	}
}

func TestReadSysfsNoBattery(t *testing.T) {
	for _, dir := range []string{
		filepath.Join("testdata", "sysfs", "desktop"), // AC adapter and a wireless mouse
		filepath.Join("testdata", "sysfs", "missing"),
	} {
		if _, err := ReadSysfs(dir); !errors.Is(err, ErrNoBattery) {
			t.Errorf("%s: err = %v, want ErrNoBattery", dir, err)
		}
	}
}

func assertInfo(t *testing.T, got, want *Info) {
	t.Helper()
	g, _ := json.MarshalIndent(got, "", "  ")
	w, _ := json.MarshalIndent(want, "", "  ")
	if string(g) != string(w) {
		t.Errorf("got:\n%s\nwant:\n%s", g, w)
	}
}
