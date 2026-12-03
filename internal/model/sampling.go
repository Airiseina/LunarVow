package model

import "context"

type Sampling struct {
	Temperature, PresencePenalty, FrequencyPenalty *float64
}

type SamplingAdapter interface {
	GenerateWithOptions(context.Context, Target, []Message, int, Sampling) (Result, error)
}

// Zero deployment values omit the option for compatible gateways.
func NewSampling(temperature, presence, frequency float64) Sampling {
	var s Sampling
	if temperature != 0 {
		s.Temperature = &temperature
	}
	if presence != 0 {
		s.PresencePenalty = &presence
	}
	if frequency != 0 {
		s.FrequencyPenalty = &frequency
	}
	return s
}
