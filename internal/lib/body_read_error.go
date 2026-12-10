package lib

// BodyReadError marks an error that came from reading the body of an HTTP
// response. Its message is the message of the cause.
type BodyReadError struct {
	Err error
}

func (e *BodyReadError) Error() string { return e.Err.Error() }

func (e *BodyReadError) Unwrap() error { return e.Err }
