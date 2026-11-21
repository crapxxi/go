package gosis1

import (
	"fmt"
	"time"
)

func (s *TaskService) CreateTask(input URLInput) (*Task, error) {
	if _, err := s.parser.Parse(input); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id := fmt.Sprintf("task-%d", s.nextId)
	s.nextId++

	now := time.Now()
	task := &Task{
		ID:        id,
		Status:    StatusPending,
		Input:     input,
		CreatedAt: now,
		UpdatedAt: now,
	}

	s.tasks[id] = task
	return task.clone(), nil
}

func (s *TaskService) ProcessTask(id string) (*Task, error) {
	return s.process(id, StatusPending)
}

func (s *TaskService) GetTask(id string) (*Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	task, existent := s.tasks[id]
	if !existent {
		return nil, ErrTaskNotFound
	}
	return task.clone(), nil
}

func (s *TaskService) transition(id string, from, to TaskStatus) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	task, existent := s.tasks[id]
	if !existent {
		return nil, ErrTaskNotFound
	}
	if task.Status == StatusCompleted || task.Status == StatusFailed {
		return nil, ErrTaskAlreadyHandled
	}
	if task.Status != from {
		return nil, fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, task.Status, to)
	}

	task.Status = to
	task.UpdatedAt = time.Now()
	return task.clone(), nil
}

func (s *TaskService) process(id string, from TaskStatus) (*Task, error) {
	task, err := s.transition(id, from, StatusProcessing)
	if err != nil {
		return nil, err
	}

	res, parseErr := s.parser.Parse(task.Input)

	s.mu.Lock()
	defer s.mu.Unlock()

	stored := s.tasks[id]
	stored.UpdatedAt = time.Now()
	if parseErr != nil {
		stored.Status = StatusFailed
		stored.Errormsg = parseErr.Error()
		return nil, parseErr
	}

	stored.Result = res
	stored.Status = StatusCompleted
	return stored.clone(), nil
}
