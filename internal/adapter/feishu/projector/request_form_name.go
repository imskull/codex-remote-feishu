package projector

import (
	"crypto/sha256"
	"fmt"
)

// requestFormContainerName bounds presentation-only names to Feishu's 100-byte
// limit. Callback identities and input field names remain unchanged.
func requestFormContainerName(identity string) string {
	name := "request_form_" + identity
	if len(name) <= 100 {
		return name
	}
	return fmt.Sprintf("request_form_%x", sha256.Sum256([]byte(name)))
}
