package ovsdb

import (
	"slices"

	native "github.com/ovn-kubernetes/libovsdb/ovsdb"
)

func controllerObservationSchema(schema native.DatabaseSchema) bool {
	table, present := schema.Tables["Controller"]
	bridge := schema.Tables["Bridge"].Columns["controller"]
	root, err := schema.IsRoot("Controller")
	if !present || err != nil || root || !controllerColumn(bridge, native.TypeUUID, false, 0, native.Unlimited) {
		return false
	}
	ref, _ := bridge.TypeObj.Key.RefTable()
	strength, _ := bridge.TypeObj.Key.RefType()
	target, connection, role := table.Columns["target"], table.Columns["is_connected"], table.Columns["role"]
	if ref != "Controller" || strength != "strong" ||
		!controllerColumn(target, native.TypeString, false, 1, 1) ||
		!controllerColumn(connection, native.TypeBoolean, true, 1, 1) ||
		!controllerColumn(role, native.TypeString, true, 0, 1) {
		return false
	}
	roles := role.TypeObj.Key.Enum
	return len(target.TypeObj.Key.Enum) == 0 && len(connection.TypeObj.Key.Enum) == 0 &&
		len(roles) == 3 && slices.Contains(roles, any("master")) &&
		slices.Contains(roles, any("slave")) && slices.Contains(roles, any("other"))
}

func controllerColumn(column *native.ColumnSchema, typ string, ephemeral bool, min, max int) bool {
	return column != nil && column.TypeObj != nil && column.TypeObj.Key != nil &&
		column.TypeObj.Key.Type == typ && column.TypeObj.Value == nil && column.Ephemeral() == ephemeral &&
		column.TypeObj.Min() == min && column.TypeObj.Max() == max
}
