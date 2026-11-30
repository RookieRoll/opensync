package httpapi

import "time"

// nowFn is the clock used for cookies; tests override it.
var nowFn = time.Now
