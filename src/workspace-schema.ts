/** The current workspace schema. There is no implicit conversion of older databases. */
export const WORKSPACE_SCHEMA_VERSION = 5;
export const WORKSPACE_SCHEMA = `
CREATE TABLE documents (
        id TEXT PRIMARY KEY, project_id TEXT NOT NULL, revision INTEGER NOT NULL,
        title TEXT NOT NULL, folder TEXT NOT NULL, starred INTEGER NOT NULL DEFAULT 0,
        tags TEXT NOT NULL, updated_at TEXT NOT NULL, endpoints TEXT NOT NULL
      );
      CREATE TABLE document_versions (
        document_id TEXT NOT NULL REFERENCES documents(id), revision INTEGER NOT NULL,
        content TEXT NOT NULL, hash TEXT NOT NULL, created_at TEXT NOT NULL,
        PRIMARY KEY(document_id, revision)
      );
      CREATE TABLE releases (
        id TEXT PRIMARY KEY, document_id TEXT NOT NULL, revision INTEGER NOT NULL,
        hash TEXT NOT NULL, created_at TEXT NOT NULL,
        FOREIGN KEY(document_id,revision) REFERENCES document_versions(document_id,revision)
      );
      CREATE TABLE workspace_events (
        sequence INTEGER PRIMARY KEY AUTOINCREMENT, entity_id TEXT NOT NULL,
        type TEXT NOT NULL, at TEXT NOT NULL, data TEXT NOT NULL
      );
      CREATE INDEX workspace_events_entity ON workspace_events(entity_id,sequence);
      CREATE TABLE edit_conflicts (
        id TEXT PRIMARY KEY, document_id TEXT NOT NULL, revision INTEGER NOT NULL,
        content TEXT NOT NULL, created_at TEXT NOT NULL
      );
      CREATE TABLE document_drafts (
        document_id TEXT PRIMARY KEY REFERENCES documents(id), revision INTEGER NOT NULL,
        base_revision INTEGER NOT NULL, payload TEXT NOT NULL, updated_at TEXT NOT NULL
      );
      CREATE TABLE activations (
        id TEXT PRIMARY KEY, run_id TEXT NOT NULL, project_id TEXT NOT NULL,
        scenario_id TEXT NOT NULL, selections TEXT NOT NULL, status TEXT NOT NULL,
        created_at TEXT NOT NULL, updated_at TEXT NOT NULL, error TEXT
      );
      CREATE INDEX activations_run ON activations(run_id,created_at);

  CREATE TABLE artifacts (hash TEXT PRIMARY KEY, size INTEGER NOT NULL CHECK(size>=0), media_type TEXT NOT NULL);
  CREATE TABLE requirement_versions (
    project_id TEXT NOT NULL, requirement_id TEXT NOT NULL, version_id TEXT NOT NULL,
    payload_hash TEXT NOT NULL, payload TEXT NOT NULL, created_at TEXT NOT NULL,
    PRIMARY KEY(project_id,requirement_id,version_id)
  );
  CREATE TABLE case_versions (
    project_id TEXT NOT NULL, case_id TEXT NOT NULL, version_id TEXT NOT NULL,
    payload_hash TEXT NOT NULL, payload TEXT NOT NULL, created_at TEXT NOT NULL,
    PRIMARY KEY(project_id,case_id,version_id)
  );
  CREATE TABLE asset_heads (
    project_id TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('requirement','case')),
    entity_id TEXT NOT NULL, version_id TEXT NOT NULL, PRIMARY KEY(project_id,kind,entity_id)
  );
  CREATE TABLE asset_sources (
    project_id TEXT NOT NULL, kind TEXT NOT NULL, entity_id TEXT NOT NULL, version_id TEXT NOT NULL,
    source_key TEXT NOT NULL, source_hash TEXT NOT NULL REFERENCES artifacts(hash), source TEXT NOT NULL,
    parameter_hash TEXT, converter_version TEXT NOT NULL,
    PRIMARY KEY(project_id,kind,entity_id,version_id,source_key)
  );
  CREATE INDEX sources_lookup ON asset_sources(project_id,source_hash,parameter_hash);
  CREATE TABLE asset_files (
    project_id TEXT NOT NULL, kind TEXT NOT NULL, entity_id TEXT NOT NULL, version_id TEXT NOT NULL,
    path TEXT NOT NULL, artifact_hash TEXT NOT NULL REFERENCES artifacts(hash),
    PRIMARY KEY(project_id,kind,entity_id,version_id,path)
  );
  CREATE TRIGGER asset_files_no_update BEFORE UPDATE ON asset_files BEGIN SELECT RAISE(ABORT,'immutable asset file'); END;
  CREATE TRIGGER asset_files_no_delete BEFORE DELETE ON asset_files BEGIN SELECT RAISE(ABORT,'immutable asset file'); END;
  CREATE TABLE case_coverage (
    project_id TEXT NOT NULL, case_id TEXT NOT NULL, case_version_id TEXT NOT NULL,
    requirement_id TEXT NOT NULL, requirement_version_id TEXT NOT NULL, clause_id TEXT NOT NULL, check_id TEXT NOT NULL, payload TEXT NOT NULL,
    PRIMARY KEY(project_id,case_id,case_version_id,requirement_id,clause_id,check_id),
    FOREIGN KEY(project_id,case_id,case_version_id) REFERENCES case_versions(project_id,case_id,version_id),
    FOREIGN KEY(project_id,requirement_id,requirement_version_id) REFERENCES requirement_versions(project_id,requirement_id,version_id)
  );
  CREATE TABLE suite_snapshots (
    project_id TEXT NOT NULL, snapshot_id TEXT NOT NULL, payload_hash TEXT NOT NULL, payload TEXT NOT NULL, created_at TEXT NOT NULL,
    PRIMARY KEY(project_id,snapshot_id)
  );
  CREATE TABLE runs (
    id TEXT PRIMARY KEY, project_id TEXT NOT NULL, snapshot_id TEXT NOT NULL, snapshot_hash TEXT NOT NULL,
    request_payload TEXT NOT NULL, created_at TEXT NOT NULL,
    FOREIGN KEY(project_id,snapshot_id) REFERENCES suite_snapshots(project_id,snapshot_id)
  );
  CREATE TABLE requests (
    project_id TEXT NOT NULL, request_id TEXT NOT NULL, payload_hash TEXT NOT NULL, run_id TEXT NOT NULL UNIQUE REFERENCES runs(id),
    PRIMARY KEY(project_id,request_id)
  );
  CREATE TABLE expected_cases (
    run_id TEXT NOT NULL REFERENCES runs(id), ordinal INTEGER NOT NULL CHECK(ordinal>=0),
    case_id TEXT NOT NULL, case_version_id TEXT NOT NULL, bundle_hash TEXT NOT NULL,
    PRIMARY KEY(run_id,case_id), UNIQUE(run_id,ordinal)
  );
  CREATE TABLE attempts (
    id TEXT PRIMARY KEY, run_id TEXT NOT NULL, case_id TEXT NOT NULL,
    generation INTEGER NOT NULL DEFAULT 0 CHECK(generation>=0), active INTEGER NOT NULL DEFAULT 0 CHECK(active IN (0,1)),
    activation_id TEXT, owner_id TEXT,
    phase TEXT NOT NULL DEFAULT 'open' CHECK(phase IN ('open','stopping','draining','sealed','terminal')),
    seal_sequence INTEGER, unresolved TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
    UNIQUE(run_id,case_id), FOREIGN KEY(run_id,case_id) REFERENCES expected_cases(run_id,case_id)
  );
  CREATE TABLE attempt_facts (
    server_sequence INTEGER PRIMARY KEY AUTOINCREMENT, fact_id TEXT NOT NULL UNIQUE,
    attempt_id TEXT NOT NULL REFERENCES attempts(id), generation INTEGER NOT NULL CHECK(generation>0),
    category TEXT NOT NULL, entity_key TEXT NOT NULL, edge TEXT NOT NULL,
    binding_key TEXT, payload_hash TEXT NOT NULL, payload TEXT NOT NULL, acknowledged_at TEXT NOT NULL,
    UNIQUE(attempt_id,category,entity_key,edge), UNIQUE(attempt_id,binding_key)
  );
  CREATE INDEX fact_cursor ON attempt_facts(attempt_id,server_sequence);
  CREATE TABLE cleanup_permits (
    id TEXT PRIMARY KEY, attempt_id TEXT NOT NULL REFERENCES attempts(id), generation INTEGER NOT NULL,
    resources TEXT NOT NULL, actions TEXT NOT NULL, created_at TEXT NOT NULL
  );
  CREATE TABLE attempt_lifecycle (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT, attempt_id TEXT NOT NULL REFERENCES attempts(id),
    generation INTEGER NOT NULL, from_phase TEXT NOT NULL, to_phase TEXT NOT NULL, at TEXT NOT NULL, detail TEXT NOT NULL
  );


  CREATE TABLE trace_candidates (
    candidate_id TEXT PRIMARY KEY, schema_version INTEGER NOT NULL CHECK(schema_version=2), revision_id TEXT NOT NULL UNIQUE,
    artifact_hash TEXT NOT NULL REFERENCES artifacts(hash), artifact_size INTEGER NOT NULL, media_type TEXT NOT NULL,
    attempt_id TEXT NOT NULL REFERENCES attempts(id), generation INTEGER NOT NULL, scope_instance_id TEXT NOT NULL,
    lookup_key TEXT NOT NULL, case_id TEXT NOT NULL, scope_id TEXT NOT NULL, created_at TEXT NOT NULL
  );
  CREATE INDEX trace_candidate_scope ON trace_candidates(case_id,scope_id,lookup_key);
  CREATE TABLE trace_publications (
    publication_id TEXT PRIMARY KEY, schema_version INTEGER NOT NULL CHECK(schema_version=2),
    attempt_id TEXT NOT NULL REFERENCES attempts(id), generation INTEGER NOT NULL, manifest_hash TEXT NOT NULL,
    seal_sequence INTEGER NOT NULL, payload_hash TEXT NOT NULL, payload TEXT NOT NULL
  );
  CREATE TABLE trace_revisions (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT, revision_id TEXT NOT NULL UNIQUE,
    candidate_id TEXT NOT NULL UNIQUE REFERENCES trace_candidates(candidate_id),
    publication_id TEXT NOT NULL REFERENCES trace_publications(publication_id)
  );
  CREATE TABLE trace_disabled (
    revision_id TEXT PRIMARY KEY REFERENCES trace_revisions(revision_id), reason TEXT NOT NULL, disabled_at TEXT NOT NULL
  );


  CREATE TABLE model_policies (
    attempt_id TEXT NOT NULL REFERENCES attempts(id), generation INTEGER NOT NULL,
    configuration_hash TEXT NOT NULL, payload_hash TEXT NOT NULL, payload TEXT NOT NULL,
    PRIMARY KEY(attempt_id,generation)
  );
  CREATE TRIGGER model_policies_no_update BEFORE UPDATE ON model_policies BEGIN SELECT RAISE(ABORT,'immutable model policy'); END;
  CREATE TRIGGER model_policies_no_delete BEFORE DELETE ON model_policies BEGIN SELECT RAISE(ABORT,'immutable model policy'); END;
  CREATE TABLE model_requests (
    request_id TEXT PRIMARY KEY, attempt_id TEXT NOT NULL, generation INTEGER NOT NULL,
    scope_instance_id TEXT NOT NULL, owner_id TEXT NOT NULL, request_hash TEXT NOT NULL, policy_hash TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal>0), sender_id TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('admitted','sent','completed','failed','unknown','denied')),
    sent INTEGER NOT NULL CHECK(sent IN (0,1)), reply TEXT, reply_hash TEXT, usage TEXT NOT NULL, error_code TEXT,
    created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
    FOREIGN KEY(attempt_id,generation) REFERENCES model_policies(attempt_id,generation),
    UNIQUE(attempt_id,generation,ordinal)
  );
  CREATE TRIGGER model_request_identity BEFORE UPDATE ON model_requests WHEN
    NEW.request_id<>OLD.request_id OR NEW.attempt_id<>OLD.attempt_id OR NEW.generation<>OLD.generation OR
    NEW.scope_instance_id<>OLD.scope_instance_id OR NEW.owner_id<>OLD.owner_id OR NEW.request_hash<>OLD.request_hash OR
    NEW.policy_hash<>OLD.policy_hash OR NEW.ordinal<>OLD.ordinal OR NEW.sender_id<>OLD.sender_id OR NEW.created_at<>OLD.created_at
    BEGIN SELECT RAISE(ABORT,'immutable model request identity'); END;
  CREATE TRIGGER model_request_terminal BEFORE UPDATE ON model_requests WHEN OLD.status IN ('completed','failed','unknown','denied')
    BEGIN SELECT RAISE(ABORT,'immutable model outcome'); END;
  CREATE TRIGGER model_request_no_delete BEFORE DELETE ON model_requests BEGIN SELECT RAISE(ABORT,'immutable model request'); END;
  CREATE TABLE model_events (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT, request_id TEXT NOT NULL REFERENCES model_requests(request_id),
    type TEXT NOT NULL, payload TEXT NOT NULL, created_at TEXT NOT NULL
  );
  CREATE TRIGGER model_events_no_update BEFORE UPDATE ON model_events BEGIN SELECT RAISE(ABORT,'immutable model event'); END;
  CREATE TRIGGER model_events_no_delete BEFORE DELETE ON model_events BEGIN SELECT RAISE(ABORT,'immutable model event'); END;

CREATE TRIGGER artifacts_immutable_update BEFORE UPDATE ON artifacts BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER artifacts_immutable_delete BEFORE DELETE ON artifacts BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER requirement_versions_immutable_update BEFORE UPDATE ON requirement_versions BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER requirement_versions_immutable_delete BEFORE DELETE ON requirement_versions BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER case_versions_immutable_update BEFORE UPDATE ON case_versions BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER case_versions_immutable_delete BEFORE DELETE ON case_versions BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER asset_sources_immutable_update BEFORE UPDATE ON asset_sources BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER asset_sources_immutable_delete BEFORE DELETE ON asset_sources BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER case_coverage_immutable_update BEFORE UPDATE ON case_coverage BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER case_coverage_immutable_delete BEFORE DELETE ON case_coverage BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER suite_snapshots_immutable_update BEFORE UPDATE ON suite_snapshots BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER suite_snapshots_immutable_delete BEFORE DELETE ON suite_snapshots BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER runs_immutable_update BEFORE UPDATE ON runs BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER runs_immutable_delete BEFORE DELETE ON runs BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER requests_immutable_update BEFORE UPDATE ON requests BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER requests_immutable_delete BEFORE DELETE ON requests BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER expected_cases_immutable_update BEFORE UPDATE ON expected_cases BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER expected_cases_immutable_delete BEFORE DELETE ON expected_cases BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER attempt_facts_immutable_update BEFORE UPDATE ON attempt_facts BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER attempt_facts_immutable_delete BEFORE DELETE ON attempt_facts BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER cleanup_permits_immutable_update BEFORE UPDATE ON cleanup_permits BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER cleanup_permits_immutable_delete BEFORE DELETE ON cleanup_permits BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER attempt_lifecycle_immutable_update BEFORE UPDATE ON attempt_lifecycle BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER attempt_lifecycle_immutable_delete BEFORE DELETE ON attempt_lifecycle BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_candidates_immutable_update BEFORE UPDATE ON trace_candidates BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_candidates_immutable_delete BEFORE DELETE ON trace_candidates BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_publications_immutable_update BEFORE UPDATE ON trace_publications BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_publications_immutable_delete BEFORE DELETE ON trace_publications BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_revisions_immutable_update BEFORE UPDATE ON trace_revisions BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_revisions_immutable_delete BEFORE DELETE ON trace_revisions BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_disabled_immutable_update BEFORE UPDATE ON trace_disabled BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER trace_disabled_immutable_delete BEFORE DELETE ON trace_disabled BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER attempt_identity BEFORE UPDATE ON attempts
  WHEN NEW.id<>OLD.id OR NEW.run_id<>OLD.run_id OR NEW.case_id<>OLD.case_id OR NEW.created_at<>OLD.created_at
  BEGIN SELECT RAISE(ABORT,'immutable Attempt identity'); END;
CREATE TRIGGER attempt_no_delete BEFORE DELETE ON attempts BEGIN SELECT RAISE(ABORT,'immutable Attempt identity'); END;
`;
