package daemon

import (
	"context"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// ideCall answers ide/model and deps/sync through the configured IdeService.
func (s *session) ideCall(ctx context.Context, req *rpc.Request) (any, error) {
	svc := s.d.cfg.Ide
	if svc == nil {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd makes no IDE models yet")
	}
	if req.Method == "deps/sync" {
		var p protocol.SyncParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return svc.Sync(ctx, p)
	}
	var p protocol.IdeModelParams
	if err := req.Decode(&p); err != nil {
		return nil, err
	}
	return svc.IdeModel(ctx, p)
}

// projectCall answers the project/* family through the configured ProjectService.
func (s *session) projectCall(ctx context.Context, req *rpc.Request) (any, error) {
	svc := s.d.cfg.Projects
	if svc == nil {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd cannot make or import projects yet")
	}
	switch req.Method {
	case "project/templates":
		var p protocol.TemplatesParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return svc.ProjectTemplates(ctx, p)
	case "project/new":
		var p protocol.NewProjectParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return svc.ProjectNew(ctx, p)
	case "project/lint":
		var p protocol.TemplateLintParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return svc.ProjectLint(ctx, p)
	case "project/export":
		var p protocol.ExportParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return svc.ProjectExport(ctx, p)
	default:
		var p protocol.ImportParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return svc.ProjectImport(ctx, p)
	}
}
