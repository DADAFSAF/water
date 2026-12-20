package acceptance

import (
	"errors"
	"regexp"
	"strconv"
)

var sourceReference = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
var bindingDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s ExpectedSide) validReferences() bool {
	for _, name := range []string{s.Service, s.Contract} {
		if name != "" && (name == "." || name == ".." || !sourceReference.MatchString(name)) {
			return false
		}
	}
	return (s.Binding == "" || publicationID.MatchString(s.Binding)) && (s.Digest == "" || bindingDigest.MatchString(s.Digest))
}

func (s ExpectedSide) checkReferences(got elapsedSide) error {
	switch {
	case s.Dataset != got.Dataset || s.Reason != got.Reason:
		return errors.New("dataset or reason differs from expectation")
	case s.Service != "" && s.Service != got.Service:
		return errors.New("service differs from expectation")
	case s.Contract != "" && s.Contract != got.Contract:
		return errors.New("contract differs from expectation")
	case s.Binding != "" && s.Binding != got.Binding:
		return errors.New("binding ID differs from expectation")
	case s.Digest != "" && s.Digest != got.Digest:
		return errors.New("binding digest differs from expectation")
	}
	return nil
}

func (r ExpectedRecord) validDirectory() bool {
	for _, id := range []string{r.Module, r.Endpoint} {
		if id == "" {
			continue
		}
		value, err := strconv.ParseInt(id, 10, 64)
		if err != nil || value <= 0 || strconv.FormatInt(value, 10) != id {
			return false
		}
	}
	return true
}

// Check every delivery of the selected revision, even when a matching copy
// arrived first. Older revisions can legitimately reference other endpoints.
func (r *ExpectedRecord) checkDirectory(got ExpectedRecord) error {
	if r == nil || r.ID != got.ID || r.Revision != got.Revision {
		return nil
	}
	if r.Module != "" && r.Module != got.Module {
		return errors.New("module ID differs from expectation")
	}
	if r.Endpoint != "" && r.Endpoint != got.Endpoint {
		return errors.New("endpoint ID differs from expectation")
	}
	return nil
}
