package main

import (
	"fmt"

	"foxesslocal/internal/api"
	"foxesslocal/internal/config"
	"foxesslocal/internal/gateway"
)

// budgetOptions turns [writes] into the gateway's budget: burst /
// recharge_per_hour for every setting (the settings may change them
// live: followBudgetSettings), per_setting overrides by feature name (an unknown
// name is a configuration error, not a silent no-op).
func budgetOptions(w config.Writes) ([]gateway.Option, error) {
	over := map[gateway.CommandKind]gateway.BudgetRate{}
	for name, n := range w.PerSetting {
		k, ok := api.FeatureKind(name)
		if !ok {
			return nil, fmt.Errorf("config: [writes.per_setting] %q is not a setting (work_mode, schedule, power_limits, current_limits, meter_compensation, battery_currents, power_limit, port_limits, eps_mode)", name)
		}
		if n < 0 {
			return nil, fmt.Errorf("config: [writes.per_setting] %s must be >= 0", name)
		}
		over[k] = gateway.HourlyRate(n, n)
	}
	if w.BurstN() < 0 {
		return nil, fmt.Errorf("config: [writes] burst must be >= 0")
	}
	if w.RechargeHourly() < 1 {
		return nil, fmt.Errorf("config: [writes] recharge_per_hour must be >= 1")
	}
	return []gateway.Option{
		gateway.WithBudgetRate(gateway.HourlyRate(w.BurstN(), w.RechargeHourly())),
		gateway.WithBudgetRateFor(over),
	}, nil
}
