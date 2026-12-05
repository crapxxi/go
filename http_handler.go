package gosis1

import (
	"encoding/json"
	"errors"
	"net/http"
)

type Server struct {
	service *TaskService
	pool    *WorkerPool
}

func NewServer(service *TaskService, pool *WorkerPool) *Server {
	return &Server{service: service, pool: pool}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks", s.createTask)
	mux.HandleFunc("GET /tasks/{id}", s.getTask)
	return mux
}

type createTaskRequest struct {
	URL string `json:"url"`
}

type createTaskResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type taskResponse struct {
	ID       string            `json:"id"`
	Status   TaskStatus        `json:"status"`
	Result   *ParsedPathResult `json:"result,omitempty"`
	ErrorMsg string            `json:"error,omitempty"`
}

type errorResponse struct {
	Error string `json:"error"`
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "malformed JSON"})
		return
	}

	task, err := s.service.CreateTask(URLInput{RawURL: req.URL})
	if err != nil {
		if errors.Is(err, ErrInvaidInput) {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "internal error"})
		return
	}

	if err := s.pool.Submit(task.ID); err != nil {
		if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrPoolStopped) {
			writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "internal error"})
		return
	}

	writeJSON(w, http.StatusAccepted, createTaskResponse{ID: task.ID, Status: "queued"})
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	task, err := s.service.GetTask(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrTaskNotFound) {
			writeJSON(w, http.StatusNotFound, errorResponse{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "internal error"})
		return
	}

	writeJSON(w, http.StatusOK, taskResponse{
		ID:       task.ID,
		Status:   task.Status,
		Result:   task.Result,
		ErrorMsg: task.Errormsg,
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
