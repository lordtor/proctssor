package nats

import (
	sdknats "github.com/lordtor/workflow-sdk/nats"
)

type ResponseStatus = sdknats.ResponseStatus

const (
	ResponseStatusSuccess = sdknats.ResponseStatusSuccess
	ResponseStatusError   = sdknats.ResponseStatusError
	ResponseStatusTimeout = sdknats.ResponseStatusTimeout
)

type WorkflowCommand = sdknats.WorkflowCommand
type ServiceResponse = sdknats.ServiceResponse
