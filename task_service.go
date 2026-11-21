package gosis1

import "sync"

type TaskService struct {
	mu     sync.RWMutex
	tasks  map[string]*Task
	parser URLParser
	nextId int
}

func NewTaskService(parser URLParser) *TaskService {
	return &TaskService{
		tasks:  make(map[string]*Task),
		parser: parser,
		nextId: 1,
	}
}
