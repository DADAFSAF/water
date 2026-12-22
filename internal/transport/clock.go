package transport

import "strconv"

// A missing clock uses the default. Explicit null must not silently select the latest state.
type optionalMicros struct {
	value *int64
}

// UnmarshalJSON accepts only a supplied integer microsecond, including zero.
func (c *optionalMicros) UnmarshalJSON(data []byte) error {
	us, err := strconv.ParseInt(string(data), 10, 64)
	if err != nil {
		return err
	}
	c.value = &us
	return nil
}
