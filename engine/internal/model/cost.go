package model

import (
	"errors"
	"math/big"
)

func estimatedCost(input, output int, budget Budget) (int64, error) {
	if input < 0 || output < 0 || budget.InputMicrosPerMillion < 0 || budget.OutputMicrosPerMillion < 0 {
		return 0, errors.New("MODEL_COST_PRICING_INVALID")
	}
	cost := new(big.Int).Mul(big.NewInt(int64(input)), big.NewInt(budget.InputMicrosPerMillion))
	cost.Add(cost, new(big.Int).Mul(big.NewInt(int64(output)), big.NewInt(budget.OutputMicrosPerMillion)))
	cost.Add(cost, big.NewInt(999999)).Quo(cost, big.NewInt(1000000))
	if !cost.IsInt64() {
		return 0, errors.New("MODEL_COST_ESTIMATE_OVERFLOW")
	}
	return cost.Int64(), nil
}
