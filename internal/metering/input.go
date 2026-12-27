package metering

import "fmt"

// DefaultPreholdOutput bounds output pre-hold when the client does not specify
// generationConfig.maxOutputTokens. Actual settlement always bills real usage.
const DefaultPreholdOutput int64 = 8192

type Input struct {
	Tokens    int64  `json:"tokens"`
	Upper     int64  `json:"upper"`
	Method    string `json:"method"`
	Version   string `json:"version"`
	MaxOutput int64  `json:"max_output"`
}

// EstimateInput computes a fast (<1ms) local pre-hold estimate from request
// payload size without inspecting or restricting request fields/modalities.
func EstimateInput(body []byte, clientMaxOutput *int64, modelMaxOutput, modelContext int64) (Input, error) {
	if modelMaxOutput < 1 {
		return Input{}, fmt.Errorf("%w: model max_output %d must be at least 1 for input estimation", ErrUsage, modelMaxOutput)
	}
	maxOut := min(modelMaxOutput, DefaultPreholdOutput)
	if clientMaxOutput != nil && *clientMaxOutput > 0 {
		maxOut = min(*clientMaxOutput, modelMaxOutput)
	}
	tokens := int64(len(body)) / 4
	if tokens < 1 && len(body) > 0 {
		tokens = 1
	}
	upper := tokens
	if modelContext > 0 && upper > modelContext {
		upper = modelContext
	}
	return Input{
		Tokens:    tokens,
		Upper:     upper,
		Method:    "local-bytes-v1",
		Version:   "local-bytes-v1",
		MaxOutput: maxOut,
	}, nil
}
