package api

import "net/http"

func (s *Server) handleReleaseFilePreview(w http.ResponseWriter, r *http.Request, appID string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !s.trustedOrigin(r) {
		w.Header().Del("Access-Control-Allow-Origin")
		writeError(w, http.StatusForbidden, "preview origin not allowed")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	preview, err := s.Publisher.PreviewFile(r.Context(), appID, r.URL.Query().Get("path"))
	if err != nil {
		writePublisherError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleFindingContext(w http.ResponseWriter, r *http.Request, appID string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !s.trustedOrigin(r) {
		w.Header().Del("Access-Control-Allow-Origin")
		writeError(w, http.StatusForbidden, "preview origin not allowed")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	query := r.URL.Query()
	result, err := s.Publisher.FindingContext(appID, query.Get("candidateId"), query.Get("fingerprint"), query.Get("expanded") == "true")
	if err != nil {
		writePublisherError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
