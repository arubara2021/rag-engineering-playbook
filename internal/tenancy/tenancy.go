package tenancy

import (
	"errors"
	"net/http"
	"strings"
)

// Validate normalizes and checks a tenant identifier at every service edge.
func Validate(tenantID string) (string, error) {
	tenant := strings.TrimSpace(tenantID)
	if tenant == "" {
		return "", errors.New("tenant_id is required")
	}
	if len(tenant) > 128 {
		return "", errors.New("tenant_id exceeds 128 characters")
	}
	return tenant, nil
}

// HeaderMatches enforces consistency when the optional X-Tenant-ID header is
// supplied alongside the body tenant_id.
func HeaderMatches(r *http.Request, tenantID string) bool {
	header := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	return header == "" || header == tenantID
}
