package models

// CodeGenerateRequest describes a request to create a temporary code.
type CodeGenerateRequest struct {
	Owner             string `json:"owner" binding:"required,max=4096"`
	Digits            int    `json:"digits" binding:"required,min=1,max=128"`
	ExpirationSeconds uint64 `json:"expiration_seconds" binding:"required,min=1"`
}

// CodeValidateRequest contains the code submitted for validation.
type CodeValidateRequest struct {
	Code string `json:"code" binding:"required"`
}
