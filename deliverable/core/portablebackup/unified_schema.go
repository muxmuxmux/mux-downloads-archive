package portablebackup

import "strings"

const (
	unifiedScope      = "unified-storage"
	unifiedDB         = "storage.sqlite"
	unifiedVersion    = 6
	unifiedPlainMagic = "MOST-PORTABLE-PLAIN/1\n"
	// The USTAR size field contains 11 octal digits. The entry count limit
	// bounds metadata and also gives the maximum aggregate representable here.
	unifiedPageSize             = 4096
	MaxPortableEntryBytes int64 = 1<<33 - 1
	maxUnifiedBytes             = MaxPortableEntryBytes * maxEntries
	tarBlockSize                = 512
	ageChunkBytes               = 1 << 16
	ageChunkOverhead            = 16
	ageMaxHeaderBytes           = 2 << 20 // age v1.3.2 internal/format limit
	ageStreamNonceBytes         = 16
	maxUnifiedTar               = maxUnifiedBytes + (maxEntries+1)*(2*tarBlockSize-1) + maxManifestBytes + 2*tarBlockSize
	maxUnifiedStream            = maxUnifiedTar + ((maxUnifiedTar+ageChunkBytes-1)/ageChunkBytes)*ageChunkOverhead + ageMaxHeaderBytes + ageStreamNonceBytes
)

type unifiedTable struct {
	name, category, columns, key, projection string
}

func (t unifiedTable) ddl() string {
	return "CREATE TABLE " + t.name + " (network TEXT NOT NULL, " + t.columns + ", PRIMARY KEY (" + t.key + ")) STRICT, WITHOUT ROWID"
}

func (t unifiedTable) columnNames() string {
	names := []string{"network"}
	for _, column := range strings.Split(t.columns, ", ") {
		name, _, _ := strings.Cut(column, " ")
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

func (t unifiedTable) carried() unifiedTable {
	t.name = "carried_" + t.name
	t.columns = "archive_id TEXT NOT NULL CHECK (length(archive_id) = 64 AND archive_id NOT GLOB '*[^0-9a-f]*'), " + t.columns
	t.key = "archive_id, " + t.key
	return t
}

func unifiedBaseTables(version int) []unifiedTable {
	if version >= 6 {
		return unifiedTables
	}
	tables := make([]unifiedTable, 0, len(unifiedTables))
	for _, table := range unifiedTables {
		if table.name == "contact_decisions" || table.name == "contact_superseded" || (version < 5 && table.name == "account_labels") || (version < 4 &&
			(table.name == "contact_details" || table.name == "device_contact_details")) {
			continue
		}
		tables = append(tables, table)
	}
	return tables
}

func unifiedSchemaTables(version int) []unifiedTable {
	base := unifiedBaseTables(version)
	tables := append([]unifiedTable(nil), base...)
	if version >= 2 {
		for _, t := range base {
			tables = append(tables, t.carried())
		}
	}
	return tables
}

const carriedIdentityRefs = "carried_identity_refs"

const carriedIdentityRefsDDL = "CREATE TABLE " + carriedIdentityRefs + " (" +
	"archive_id TEXT NOT NULL CHECK (length(archive_id) = 64 AND archive_id NOT GLOB '*[^0-9a-f]*'), " +
	"identity_id INTEGER NOT NULL, network TEXT NOT NULL, native_id TEXT NOT NULL, " +
	"PRIMARY KEY (archive_id, identity_id)) STRICT, WITHOUT ROWID"

// Each SELECT names the complete portable projection. In particular no bridge
// payload, provider URL, device path, or cursor column is copied wholesale.
var unifiedTables = []unifiedTable{
	{"accounts", "contacts", "account_id TEXT NOT NULL, kind TEXT NOT NULL, provider_id TEXT NOT NULL", "account_id",
		`SELECT network, id, kind, coalesce(login_id,'') FROM live.most_account`},
	{"account_labels", "contacts", "account_id TEXT NOT NULL, label TEXT NOT NULL", "account_id",
		`SELECT network,id,substr(remote_name,1,1024) FROM live.most_account WHERE remote_name<>''`},
	{"people", "contacts", "id INTEGER NOT NULL, name TEXT NOT NULL, avatar TEXT NOT NULL, is_self INTEGER NOT NULL, include_groups INTEGER NOT NULL, tier TEXT NOT NULL", "id",
		`SELECT 'local', id, display_name, avatar, is_self, include_groups, tier FROM live.most_person`},
	{"identities", "contacts", "id INTEGER NOT NULL, native_id TEXT NOT NULL, name TEXT NOT NULL, avatar TEXT NOT NULL, face_photo INTEGER", "id",
		`SELECT network, id, native_id, display_name, avatar, CASE WHEN network = 'gphotos' AND json_valid(extra) THEN
   CASE WHEN json_type(extra,'$.face_photo') = 'integer' THEN json_extract(extra,'$.face_photo') END END FROM live.most_identity`},
	{"identity_keys", "contacts", "identity_id INTEGER NOT NULL, kind TEXT NOT NULL, value TEXT NOT NULL", "identity_id, kind, value",
		`SELECT i.network, k.identity_id, k.type, k.value FROM live.most_identity_key k JOIN live.most_identity i ON i.id=k.identity_id`},
	{"person_identities", "contacts", "person_id INTEGER NOT NULL, identity_id INTEGER NOT NULL, source TEXT NOT NULL, confidence REAL NOT NULL", "person_id, identity_id",
		`SELECT i.network, p.person_id, p.identity_id, p.source, p.confidence FROM live.most_person_identity p JOIN live.most_identity i ON i.id=p.identity_id`},
	{"contact_decisions", "contacts", "op_id TEXT NOT NULL, timestamp INTEGER NOT NULL, kind TEXT NOT NULL, args TEXT NOT NULL", "op_id",
		`SELECT 'local',op_id,ts,kind,json_object(
			'identities',json(coalesce(args->'$.identities','[]')),
			'off',json(coalesce(args->'$.off','[]')),
			'from',json(coalesce(args->'$.from','[]')))
		FROM live.most_merge_op WHERE kind IN ('merge','split') AND json_valid(args)
			AND NOT EXISTS (SELECT 1 FROM json_each(coalesce(args->'$.identities','[]')) WHERE value->>'$.network'='mux_archive')
			AND NOT EXISTS (SELECT 1 FROM json_each(coalesce(args->'$.off','[]')) WHERE value->>'$.network'='mux_archive')
			AND NOT EXISTS (SELECT 1 FROM json_each(coalesce(args->'$.from','[]')) WHERE value->>'$.network'='mux_archive')`},

	{"contact_superseded", "contacts", "contact_id INTEGER NOT NULL", "contact_id",
		`SELECT 'local',0 WHERE 0`},

	{"directory_links", "contacts", "identity_id INTEGER NOT NULL, account_id TEXT NOT NULL, origin TEXT NOT NULL, relation TEXT NOT NULL, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL", "identity_id, account_id, origin",
		`SELECT coalesce(a.network,i.network), d.identity_id,d.account_id,d.origin,d.relation,d.first_seen,d.last_seen FROM live.most_identity_source d
   JOIN live.most_identity i ON i.id=d.identity_id LEFT JOIN live.most_account a ON a.id=d.account_id WHERE d.origin <> 'search'`},
	{"conversations", "history", "id INTEGER NOT NULL, account_id TEXT NOT NULL, provider_id TEXT NOT NULL, native_id TEXT NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, thread_kind TEXT NOT NULL, person_id INTEGER", "id",
		`SELECT coalesce(a.network,'local'),c.id,c.account_id,coalesce(a.login_id,''),c.native_id,c.kind,c.title,c.thread_kind,c.thread_person_id
   FROM live.most_conversation c LEFT JOIN live.most_account a ON a.id=c.account_id WHERE c.kind <> 'story_feed'`},
	{"conversation_members", "history", "conversation_id INTEGER NOT NULL, identity_id INTEGER NOT NULL", "conversation_id, identity_id",
		`SELECT c.network,m.conversation_id,m.identity_id FROM live.most_conversation_identity m JOIN conversations c ON c.id=m.conversation_id`},
	{"messages", "history", "id INTEGER NOT NULL, conversation_id INTEGER NOT NULL, native_id TEXT NOT NULL, kind TEXT NOT NULL, sender_id INTEGER, outgoing INTEGER NOT NULL, timestamp INTEGER NOT NULL, summary TEXT NOT NULL, retained INTEGER NOT NULL, relates_to TEXT NOT NULL, relation_type TEXT NOT NULL, attachment TEXT NOT NULL, attachment_unavailable INTEGER NOT NULL", "id",
		`SELECT c.network,i.id,i.conversation_id,i.native_id,i.kind,i.sender_identity_id,i.from_me,i.ts,coalesce(d.body,i.summary),d.item_id IS NOT NULL,
   i.relates_to,i.relation_type,CASE WHEN i.kind='message' THEN coalesce(d.blob_ref,i.blob_ref) ELSE '' END,0
   FROM live.most_item i JOIN conversations c ON c.id=i.conversation_id AND c.account_id=i.account_id
   LEFT JOIN live.most_deleted_content d ON d.item_id=i.id
   WHERE i.kind IN ('message','email') AND i.send_status IN ('','sent','delivered','read')`},
	{"message_participants", "history", "message_id INTEGER NOT NULL, identity_id INTEGER NOT NULL, role TEXT NOT NULL", "message_id, identity_id, role",
		`SELECT m.network,p.item_id,p.identity_id,p.role FROM live.most_item_identity p JOIN messages m ON m.id=p.item_id`},

	{"graph_entities", "graph", "id INTEGER NOT NULL, kind TEXT NOT NULL, key TEXT NOT NULL, label TEXT NOT NULL", "id",
		`SELECT 'local',id,type,key,label FROM graph.g_entity`},
	{"graph_observations", "graph", "id INTEGER NOT NULL, source TEXT NOT NULL, account_id TEXT NOT NULL, source_ref TEXT NOT NULL, observed_ts INTEGER NOT NULL, extractor TEXT NOT NULL, extractor_version INTEGER NOT NULL, raw_hash TEXT NOT NULL", "id",
		`SELECT 'local',id,source,account_id,CASE WHEN instr(source_ref,'://')=0 THEN source_ref ELSE '' END,observed_ts,extractor,extractor_version,raw_hash FROM graph.g_observation`},
	{"graph_claims", "graph", "id INTEGER NOT NULL, subject INTEGER NOT NULL, predicate TEXT NOT NULL, object INTEGER, value TEXT NOT NULL, qualifiers TEXT NOT NULL, valid_from INTEGER, valid_to INTEGER, method TEXT NOT NULL, confidence REAL NOT NULL, status TEXT NOT NULL, created_ts INTEGER NOT NULL", "id",
		`SELECT 'local',id,subject,predicate,object,
   CASE WHEN instr(value,'://')=0 THEN value ELSE '{}' END,
   CASE WHEN instr(qualifiers,'://')=0 THEN qualifiers ELSE '{}' END,
   valid_from,valid_to,method,confidence,status,created_ts FROM graph.g_claim`},
	{"graph_evidence", "graph", "claim_id INTEGER NOT NULL, observation_id INTEGER NOT NULL, role TEXT NOT NULL", "claim_id, observation_id",
		`SELECT 'local',claim_id,observation_id,role FROM graph.g_claim_evidence`},
	{"graph_claim_links", "graph", "from_claim INTEGER NOT NULL, to_claim INTEGER NOT NULL, kind TEXT NOT NULL", "from_claim, to_claim, kind",
		`SELECT 'local',from_claim,to_claim,kind FROM graph.g_claim_link`},
	{"graph_edits", "graph", "id INTEGER NOT NULL, timestamp INTEGER NOT NULL, kind TEXT NOT NULL, args TEXT NOT NULL", "id",
		`SELECT 'local',op_id,ts,kind,args FROM graph.g_user_op WHERE instr(args,'://')=0`},
	{"google_photos", "photos", "id INTEGER NOT NULL, photo_key TEXT NOT NULL, title TEXT NOT NULL, taken_ts INTEGER NOT NULL, size INTEGER NOT NULL, media_path TEXT NOT NULL, city TEXT NOT NULL, region TEXT NOT NULL, country TEXT NOT NULL, latitude REAL, longitude REAL, updated_ts INTEGER NOT NULL", "id",
		`SELECT 'gphotos',id,photo_key,title,taken_ts,size,media_path,city,region,country,lat1,lon1,updated_ts FROM live.most_gphotos_photo`},
	{"google_photo_tags", "photos", "photo_id INTEGER NOT NULL, name_key TEXT NOT NULL", "photo_id, name_key",
		`SELECT 'gphotos',photo_id,name_key FROM live.most_gphotos_tag`},
	{"google_photo_media", "photos", "path TEXT NOT NULL, size INTEGER NOT NULL", "path",
		`SELECT 'gphotos',path,size FROM live.most_gphotos_media`},
	{"google_photo_imports", "photos", "id INTEGER NOT NULL, name TEXT NOT NULL, size INTEGER NOT NULL, origin TEXT NOT NULL, export_id TEXT NOT NULL, part_index INTEGER NOT NULL, bytes INTEGER NOT NULL, sidecars INTEGER NOT NULL, photos INTEGER NOT NULL, updated_ts INTEGER NOT NULL, done_ts INTEGER NOT NULL", "id",
		`SELECT 'gphotos',id,name,size,origin,export_id,part_index,bytes,sidecars,photos,updated_ts,done_ts FROM live.most_gphotos_part WHERE state='done'`},
	{"google_photo_faces", "photos", "identity_id INTEGER NOT NULL, native_id TEXT NOT NULL, person_id INTEGER, photo_id INTEGER, avatar TEXT NOT NULL", "identity_id",
		`SELECT i.network,i.id,i.native_id,(SELECT min(link.person_id) FROM live.most_person_identity link WHERE link.identity_id=i.id),
   i.face_photo,i.avatar FROM identities i WHERE i.network='gphotos'`},

	{"device_photos", "photos", "id INTEGER NOT NULL, taken_ts INTEGER NOT NULL, mime TEXT NOT NULL, city TEXT NOT NULL, region TEXT NOT NULL, country TEXT NOT NULL, latitude REAL, longitude REAL", "id",
		`SELECT 'local',id,taken_ts,mime,city,region,country,lat2,lon2 FROM live.most_device_photo`},
	{"device_photo_links", "photos", "photo_id INTEGER NOT NULL, identity_network TEXT NOT NULL, native_id TEXT NOT NULL, state TEXT NOT NULL, decided_ts INTEGER NOT NULL", "photo_id, identity_network, native_id",
		`SELECT 'local',photo_id,network,native_id,state,decided_ts FROM live.most_device_photo_person`},
	{"photo_choices", "photos", "scope TEXT NOT NULL, identity TEXT NOT NULL, conversation TEXT NOT NULL, blob TEXT NOT NULL, logo TEXT NOT NULL, members INTEGER NOT NULL, updated_ts INTEGER NOT NULL", "scope",
		`SELECT 'local',scope,coalesce(value->>'$.identity',''),coalesce(value->>'$.conversation',''),
   coalesce(value->>'$.blob',''),coalesce(value->>'$.logo',''),coalesce(value->>'$.members',0),updated_ts
   FROM live.most_pref WHERE key='photo' AND json_valid(value)`},
	{"default_channels", "preferences", "scope TEXT NOT NULL, conversation TEXT NOT NULL, address TEXT NOT NULL, account_id TEXT NOT NULL, updated_ts INTEGER NOT NULL", "scope",
		`SELECT 'local',scope,coalesce(value->>'$.conversation',''),coalesce(value->>'$.address',''),
   coalesce(value->>'$.account',''),updated_ts FROM live.most_pref WHERE key='default_channel' AND json_valid(value)`},
	{"pins", "preferences", "thread_key TEXT NOT NULL, pinned INTEGER NOT NULL, position INTEGER NOT NULL, updated_ts INTEGER NOT NULL", "thread_key",
		`SELECT 'local',thread_key,pinned,position,updated_ts FROM live.most_pin`},
	{"archived_threads", "preferences", "thread_key TEXT NOT NULL, archived INTEGER NOT NULL, archived_ts INTEGER NOT NULL, updated_ts INTEGER NOT NULL", "thread_key",
		`SELECT 'local',thread_key,archived,archived_ts,updated_ts FROM live.most_archive`},
	{"discovery_overrides", "preferences", "number TEXT NOT NULL", "number",
		`SELECT 'local',number FROM live.most_discovery_always_show`},

	{"drafts", "preferences", "thread_key TEXT NOT NULL, body TEXT NOT NULL, updated_ts INTEGER NOT NULL", "thread_key",
		`SELECT 'local',thread_key,text,updated_ts FROM live.most_draft`},
	{"labels", "preferences", "id INTEGER NOT NULL, name TEXT NOT NULL, color TEXT NOT NULL, created_ts INTEGER NOT NULL, updated_ts INTEGER NOT NULL", "id",
		`SELECT 'local',id,name,color,created_ts,updated_ts FROM live.most_label`},
	{"label_threads", "preferences", "label_id INTEGER NOT NULL, thread_key TEXT NOT NULL, added_ts INTEGER NOT NULL", "label_id, thread_key",
		`SELECT 'local',label_id,thread_key,added_ts FROM live.most_label_thread`},
	{"blast_groups", "blasts", "id INTEGER NOT NULL, name TEXT NOT NULL, revision INTEGER NOT NULL, created_ts INTEGER NOT NULL", "id",
		`SELECT 'local',id,name,revision,created_ts FROM live.most_blast_group`},
	{"blast_members", "blasts", "group_id INTEGER NOT NULL, position INTEGER NOT NULL, thread_key TEXT NOT NULL, conversation_key TEXT NOT NULL", "group_id, position",
		`SELECT 'local',group_id,position,thread_key,conversation_key FROM live.most_blast_member`},
	{"blast_templates", "blasts", "id INTEGER NOT NULL, name TEXT NOT NULL, body TEXT NOT NULL", "id",
		`SELECT 'local',id,name,body FROM live.most_blast_template`},
	// Version 4 adds typed phone contacts and Most-only details.
	{"contact_details", "contacts", "scope TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, updated_ts INTEGER NOT NULL", "scope, key",
		`SELECT substr(scope, 8, instr(substr(scope, 8), '/') - 1),scope,key,value,updated_ts FROM live.most_pref
   WHERE scope GLOB 'person:*/*' AND key GLOB 'contact_detail:*' AND json_valid(value)`},
	{"device_contact_details", "contacts", "identity_id INTEGER NOT NULL, details TEXT NOT NULL", "identity_id",
		`SELECT network,id,json_extract(extra,'$.contact_details') FROM live.most_identity
   WHERE network IN ('androidcontacts','maccontacts') AND json_valid(extra) AND json_type(extra,'$.contact_details')='array'`},
}
