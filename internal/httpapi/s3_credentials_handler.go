package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/synamcps/synamcps-server/internal/models"
	"github.com/synamcps/synamcps-server/internal/s3api"
)

type S3CredentialsHandler struct {
	Creds *s3api.CredStore
}

func (h *S3CredentialsHandler) Register(mux *http.ServeMux, auth func(http.Handler) http.Handler) {
	mux.Handle("GET /api/s3-credentials", auth(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/s3-credentials", auth(http.HandlerFunc(h.create)))
	mux.Handle("DELETE /api/s3-credentials/{id}", auth(http.HandlerFunc(h.revoke)))
}

func (h *S3CredentialsHandler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := principalFromRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	out, err := h.Creds.List(r.Context(), models.SubjectKeyForPrincipal(p))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, out, http.StatusOK)
}

func (h *S3CredentialsHandler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := principalFromRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	cred, err := h.Creds.Create(r.Context(), models.SubjectKeyForPrincipal(p), req.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, cred, http.StatusCreated)
}

func (h *S3CredentialsHandler) revoke(w http.ResponseWriter, r *http.Request) {
	p, ok := principalFromRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := r.PathValue("id")
	if err := h.Creds.Revoke(r.Context(), id, models.SubjectKeyForPrincipal(p)); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]string{"status": "revoked"}, http.StatusOK)
}
