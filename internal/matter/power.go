package matter

import (
	"context"

	"thingfabric.dev/go-fabric/cluster/measurement"
	"thingfabric.dev/go-fabric/cluster/spec"
	ptdef "thingfabric.dev/go-fabric/cluster/spec/powertopology"
	"thingfabric.dev/go-fabric/cluster/specserver"
	"thingfabric.dev/go-fabric/contract"
)

// plugClass is this hub's electrical reading. The library's own electrical
// class marks the power cluster as the whole Matter node. Apple Home then
// paints that one number on every tile in the bridge. Tree topology keeps
// each plug's watts on that plug.
var plugClass contract.MeasurementClass

func init() {
	var err error
	plugClass, err = contract.RegisterMeasurementKind("haopen.plug", contract.MeasurementKind{
		Name:        "Plug meter",
		ClusterID:   0x0090,
		Materialize: plugMeters,
	})
	if err != nil {
		panic(err)
	}
}

func (m *plugMeter) MatterMeasurementClass() contract.MeasurementClass {
	return plugClass
}

func plugMeters(src any, _ contract.MeasurementContext) []contract.ClusterServer {
	r, ok := src.(measurement.ElectricalReadingsSource)
	if !ok {
		return nil
	}
	power, err := measurement.NewElectricalPower(measurement.ElectricalPowerConfig{Source: r, Readings: r})
	if err != nil {
		return nil
	}
	topology, err := specserver.New(ptdef.Definition, specserver.Selection{Features: uint32(ptdef.FeatureTreeTopology)}, specserver.Config{})
	if err != nil {
		return nil
	}
	servers := []contract.ClusterServer{power, topology}
	if r.HasEnergy() {
		energy, err := measurement.NewElectricalEnergy(measurement.ElectricalEnergyConfig{Source: wattHours{r}})
		if err != nil {
			return nil
		}
		servers = append(servers, energy)
	}
	return servers
}

// wattHours is the energy counter. The power server reads watts from the
// same meter; this adapter is what the energy server asks for.
type wattHours struct {
	r measurement.ElectricalReadingsSource
}

func (w wattHours) MatterMeasurementClass() contract.MeasurementClass { return plugClass }

func (w wattHours) MatterFloatValue() (float64, bool) { return w.r.Energy() }

func (w wattHours) OnMatterValueChanged(cb func()) func() {
	n, ok := w.r.(contract.ChangeNotifier)
	if !ok || n == nil {
		return func() {}
	}
	return n.OnMatterValueChanged(cb)
}

func topologyFeature(servers []contract.ClusterServer) (uint32, bool) {
	for _, srv := range servers {
		if srv == nil || srv.MatterDescribe().ID != ptdef.ClusterID {
			continue
		}
		v, ok := srv.MatterRead(context.Background(), spec.AttrFeatureMap)
		n, is := v.(uint32)
		if !ok || !is {
			return 0, false
		}
		return n, true
	}
	return 0, false
}
