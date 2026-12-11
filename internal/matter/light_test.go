package matter

import (
	"context"
	"strings"
	"testing"

	"thingfabric.dev/go-fabric/cluster/spec"
	colorcontroldef "thingfabric.dev/go-fabric/cluster/spec/colorcontrol"
	levelcontroldef "thingfabric.dev/go-fabric/cluster/spec/levelcontrol"
	"thingfabric.dev/go-fabric/contract"

	"haopen/internal/ewelink"
)

func TestColourMapsOntoTheBulb(t *testing.T) {
	if levelToBrightness(1) != 1 || levelToBrightness(254) != 100 {
		t.Fatalf("brightness ends %d %d", levelToBrightness(1), levelToBrightness(254))
	}
	if brightnessToLevel(1) != 1 || brightnessToLevel(100) != 254 {
		t.Fatalf("level ends %d %d", brightnessToLevel(1), brightnessToLevel(100))
	}
	if warmthToMireds(0) != warmMireds || warmthToMireds(maxWarmth) != coolMireds {
		t.Fatalf("mireds ends %d %d", warmthToMireds(0), warmthToMireds(maxWarmth))
	}
	if miredsToWarmth(coolMireds) != maxWarmth || miredsToWarmth(warmMireds) != 0 {
		t.Fatalf("warmth ends %d %d", miredsToWarmth(coolMireds), miredsToWarmth(warmMireds))
	}
	prev := maxWarmth + 1
	for m := uint16(coolMireds); m <= warmMireds; m++ {
		w := miredsToWarmth(m)
		if w > prev {
			t.Fatalf("warmth stepped up at %d", m)
		}
		prev = w
	}
}

func TestColourChangeStaysPutWhenTheBulbRefuses(t *testing.T) {
	a := accessory{
		Key: "abc/0", Name: "Bedroom", On: true, Light: true,
		Device: ewelink.Device{ID: "abc", Name: "Bedroom", Traits: []string{"light"}},
	}
	d, err := openAccessory(context.Background(), &bridge{}, a)
	if err != nil {
		t.Fatal(err)
	}
	before := colorcontroldef.Wrap(d.Server(colorcontroldef.ClusterID)).Get().ColorTemperatureMireds
	ctx := contract.WithSubject(context.Background(), contract.InternalSubject())
	_, err = d.Server(colorcontroldef.ClusterID).MatterInvoke(ctx, colorcontroldef.CmdMoveToColorTemperature, colorcontroldef.MoveToColorTemperatureRequest{
		ColorTemperatureMireds: warmMireds,
		OptionsMask:            1,
		OptionsOverride:        1,
	})
	if err == nil || !strings.Contains(err.Error(), "no route") {
		t.Fatalf("colour command: %v", err)
	}
	after := colorcontroldef.Wrap(d.Server(colorcontroldef.ClusterID)).Get().ColorTemperatureMireds
	if after != before {
		t.Fatalf("colour moved from %d to %d", before, after)
	}
	levelBefore := levelcontroldef.Wrap(d.Server(levelcontroldef.ClusterID)).Get().CurrentLevel
	_, err = d.Server(levelcontroldef.ClusterID).MatterInvoke(ctx, levelcontroldef.CmdMoveToLevelWithOnOff, levelcontroldef.MoveToLevelWithOnOffRequest{
		Level:          100,
		TransitionTime: spec.Nullable[uint16]{Value: 0},
	})
	if err == nil || !strings.Contains(err.Error(), "no route") {
		t.Fatalf("brightness command: %v", err)
	}
	levelAfter := levelcontroldef.Wrap(d.Server(levelcontroldef.ClusterID)).Get().CurrentLevel
	if levelBefore == nil || levelAfter == nil || *levelAfter != *levelBefore {
		t.Fatalf("level moved from %v to %v", levelBefore, levelAfter)
	}
}
