package analyzer

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// Kişisel profilin kendisini ek bir yere kaydetmeden eski taslakları ayır.
func (s *TailorService) AssetVersion(title, company, location, description string) string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{"v2", s.masterProfile, title, company, location, description}, "\x00"))))
}
