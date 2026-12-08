package image

import "testing"

func testRaucSlot(device, bootname, state string) SlotData {
	return SlotData{
		Class:    "rootfs",
		Device:   device,
		Bootname: bootname,
		State:    state,
	}
}

func TestNormalizeRaucBootedDevicePath(t *testing.T) {
	const device = "/dev/mmcblk2p1"
	status := RaucStatus{
		Booted:      device,
		BootPrimary: "rootfs.1",
		Slots: []map[string]SlotData{
			{"rootfs.0": testRaucSlot(device, "A", "booted")},
			{"rootfs.1": testRaucSlot("/dev/mmcblk2p2", "B", "inactive")},
		},
	}
	active := status.Slots[0]["rootfs.0"]
	active.SlotStatus.Bundle.Version = "1.2.3"
	status.Slots[0]["rootfs.0"] = active

	normalizeRaucBooted(&status)

	active = status.Slots[0]["rootfs.0"]
	if status.Booted != "A" {
		t.Fatalf("booted = %q, want A", status.Booted)
	}
	if status.BootPrimary != "rootfs.1" {
		t.Fatalf("boot_primary = %q, want rootfs.1", status.BootPrimary)
	}
	if active.SlotStatus.Bundle.Version != "1.2.3" {
		t.Fatalf("bundle version = %q, want 1.2.3", active.SlotStatus.Bundle.Version)
	}
}

func TestNormalizeRaucBootedCanonical(t *testing.T) {
	status := RaucStatus{
		Booted:      "B",
		BootPrimary: "rootfs.1",
		Slots: []map[string]SlotData{
			{"rootfs.0": testRaucSlot("/dev/mmcblk2p1", "A", "inactive")},
			{"rootfs.1": testRaucSlot("/dev/mmcblk2p2", "B", "booted")},
		},
	}

	normalizeRaucBooted(&status)

	if status.Booted != "B" {
		t.Fatalf("booted = %q, want B", status.Booted)
	}
}

func TestNormalizeRaucBootedAmbiguous(t *testing.T) {
	const device = "/dev/mmcblk2p1"
	status := RaucStatus{
		Booted:      device,
		BootPrimary: "rootfs.1",
		Slots: []map[string]SlotData{
			{"rootfs.0": testRaucSlot(device, "A", "booted")},
			{"rootfs.1": testRaucSlot(device, "B", "booted")},
		},
	}

	normalizeRaucBooted(&status)

	if status.Booted != device {
		t.Fatalf("booted = %q, want unchanged %q", status.Booted, device)
	}
}
