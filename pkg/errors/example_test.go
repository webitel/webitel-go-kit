package errors_test

import (
	"fmt"

	"google.golang.org/grpc/codes"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

func ExampleFromStatus() {
	st := errors.Status(codes.NotFound, "files.file.not_found", "file 7 not found")
	fmt.Println(st.Message())

	err := errors.FromStatus(st)
	fmt.Println(errors.ID(err), errors.Code(err))
	// Output:
	// {"id":"files.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}
	// files.file.not_found NotFound
}
