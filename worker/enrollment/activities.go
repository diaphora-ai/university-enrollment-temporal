package enrollment

import (
	"encoding/json"
	"fmt"
)

//An Activities struct whose methods are the activities; it holds the HTTP client and plan ids

type Activities struct {
	DiaphoraEnabled bool
	//Client *DiaphoraClient
}

func toFml(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool, int, float64:
		return fmt.Sprintf("%v", x)
	default:
		data, _ := json.Marshal(x)
		return string(data)
	}
}

func toFMLParams(params map[string]any) map[string]string {
	result := make(map[string]string)
	for key, value := range params {
		result[key] = toFml(value)
	}
	return result
}

type ReviewInput struct {
	StudentID string `json:"student_id"`
}
