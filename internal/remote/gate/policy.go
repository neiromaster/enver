package gate

import "github.com/neiromaster/enver/internal/model"

func DangerousKey(name string) bool { return model.DangerousKey(name) }
