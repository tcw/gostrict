// want package:"pure"

// Package files uses impure functions of packages that are pure otherwise.
//
//strict:pure
package files

import (
	"fmt"
	"go/build" // want `imports "go/build" \(reads the file system`
	"path/filepath"
	"text/template"
	"time"
)

func Clock() time.Time {
	f := time.Now // want `Clock uses time.Now, which reads the clock`
	return f()
}

func List() {
	_, _ = filepath.Glob("*")                            // want `List calls filepath.Glob, which reads the file system`
	_, _ = template.ParseFiles("x")                      // want `List calls template.ParseFiles, which reads the file system`
	_, _ = template.New("x").ParseGlob("*")              // want `List calls template.Template.ParseGlob, which reads the file system`
	_, _ = template.New("x").Parse(filepath.Base("a/b")) // pure: fine
	_ = build.Default
}

var ErrAt = fmt.Errorf("at %v", time.Now()) // want `package-level var ErrAt calls time.Now, which reads the clock`

var _ = time.Now() //strict:allow purity checks that an initializer can be excused
