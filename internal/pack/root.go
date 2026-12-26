package pack

import (
	"reflect"

	"jumpkick.build/jk/protocol"
)

// addressed is params as the host gets them: the workspace root filled in where the request is
// about a workspace (one host serves every workspace whose plan needs it, so each such request
// names its own; protocol: the root field), and the token jkd answers what the request asks of it
// under, where the request may ask (the token field). Other params, and params that are not a
// struct, are answered as they are; the caller's own value is never changed.
func addressed(params any, root, token string) any {
	v := structOf(params)
	if !v.IsValid() {
		return params
	}
	to := reflect.New(v.Type()).Elem()
	to.Set(v)
	for name, value := range map[string]string{"Root": root, "Token": token} {
		if f := to.FieldByName(name); f.IsValid() && f.Kind() == reflect.String {
			f.SetString(value)
		}
	}
	return to.Interface()
}

// offlineParams is whether a request's params ask for no network (the job's or the command's
// offline setting): their Offline field, or their build request's.
func offlineParams(params any) bool {
	v := structOf(params)
	if !v.IsValid() {
		return false
	}
	if f := v.FieldByName("Offline"); f.IsValid() && f.Kind() == reflect.Bool && f.Bool() {
		return true
	}
	if f := v.FieldByName("Request"); f.IsValid() {
		r, _ := f.Interface().(*protocol.BuildRequest)
		return r != nil && r.Offline
	}
	return false
}

// structOf is the struct params hold, by value or by pointer; invalid when they hold none.
func structOf(params any) reflect.Value {
	v := reflect.ValueOf(params)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return reflect.Value{}
	}
	return v
}
