package remote

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

// Connections keeps the database and S3 connections of workspaces. The secret (password, S3 secret key)
// is sealed with the server's secret key, bound to the workspace and connection name, and only opened
// to read the source; it is never returned to callers.
type Connections struct {
	im          *Importer
	box         *auth.SecretBox
	connections domain.ConnectionRepo
	sources     domain.DataSourceRepo
}

// NewConnections keeps connections in the metadata database; im tests database connections.
func NewConnections(im *Importer, box *auth.SecretBox, connections domain.ConnectionRepo, sources domain.DataSourceRepo) *Connections {
	return &Connections{im: im, box: box, connections: connections, sources: sources}
}

// NewConnection is what creating a connection takes. Password and SecretAccessKey are stored sealed
// only.
type NewConnection struct {
	Name string
	// postgresql | mysql | s3
	Kind            string
	Host            null.String
	Port            null.Int
	Database        null.String
	Schema          null.String
	User            null.String
	Password        null.String
	Endpoint        null.String
	Region          null.String
	AccessKeyID     null.String
	SecretAccessKey null.String
}

// TableRef is a table or view a database connection can read.
type TableRef struct {
	Schema string
	Name   string
	Type   null.String
}

// List is the workspace's connections by name (without their secrets).
func (s *Connections) List(ctx context.Context, access entities.WorkspaceAccess) ([]entities.Connection, error) {
	cs, err := s.connections.List(ctx, access.WorkspaceID())
	for i := range cs {
		cs[i].Secret = ""
	}
	return cs, err
}

// Get is a connection of the workspace, without its secret.
func (s *Connections) Get(ctx context.Context, access entities.WorkspaceAccess, id int64) (entities.Connection, error) {
	c, err := s.withSecret(ctx, access, id)
	c.Secret = ""
	return c, err
}

// withSecret is a connection of the workspace with its sealed secret, for reading its source.
func (s *Connections) withSecret(ctx context.Context, access entities.WorkspaceAccess, id int64) (entities.Connection, error) {
	c, err := s.connections.Get(ctx, access.WorkspaceID(), id)
	if errors.Is(err, entities.ErrNotFound) {
		return c, apperr.NotFound("Connection not found")
	}
	return c, err
}

// Source is the connection a spec names, sealed secret included, for Importer.Preview and Export;
// none when it names none.
func (s *Connections) Source(ctx context.Context, access entities.WorkspaceAccess, spec Spec) (null.Value[entities.Connection], error) {
	if !spec.ConnectionID.Valid {
		return null.Value[entities.Connection]{}, nil
	}
	c, err := s.withSecret(ctx, access, spec.ConnectionID.Int64)
	if err != nil {
		return null.Value[entities.Connection]{}, err
	}
	return null.ValueFrom(c), nil
}

// Create checks the connection (database connections are tested by connecting), seals its secret and
// records it.
func (s *Connections) Create(ctx context.Context, access entities.WorkspaceAccess, req NewConnection) (entities.Connection, error) {
	if strings.TrimSpace(req.Name) == "" {
		return entities.Connection{}, apperr.Invalid("name is required")
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if err := duck.RequireIdentifier(name); err != nil {
		return entities.Connection{}, err
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	params, secret, err := paramsFor(kind, req)
	if err != nil {
		return entities.Connection{}, err
	}
	if _, err := s.connections.ByName(ctx, access.WorkspaceID(), name); err == nil {
		return entities.Connection{}, apperr.Conflict("A connection named '%s' already exists", name)
	} else if !errors.Is(err, entities.ErrNotFound) {
		return entities.Connection{}, err
	}
	sealed, err := s.box.Seal(secret, secretContext(access.WorkspaceID(), name))
	if err != nil {
		return entities.Connection{}, fmt.Errorf("seal connection secret: %w", err)
	}
	c := entities.Connection{
		WorkspaceID: access.WorkspaceID(), Name: name, Kind: kind, Params: params, Secret: sealed,
		CreatedBy: null.IntFrom(access.UserID), CreatedAt: entities.Now(),
	}
	if err := s.probe(ctx, c); err != nil {
		return entities.Connection{}, err
	}
	id, err := s.connections.Create(ctx, c)
	if err != nil {
		return entities.Connection{}, fmt.Errorf("record connection: %w", err)
	}
	c.ID, c.Secret = id, ""
	return c, nil
}

// paramsFor checks a new connection of kind and splits it into the settings the metadata database
// keeps in clear and its secret.
func paramsFor(kind string, req NewConnection) (map[string]any, string, error) {
	switch kind {
	case "postgresql", "mysql":
		return databaseParams(kind, req)
	case "s3":
		return s3Params(req)
	}
	return nil, "", apperr.Invalid("kind must be postgresql, mysql or s3")
}

func databaseParams(kind string, req NewConnection) (map[string]any, string, error) {
	host, err := required(req.Host, "host")
	if err != nil {
		return nil, "", err
	}
	port := int64(3306)
	if kind == "postgresql" {
		port = 5432
	}
	if req.Port.Valid {
		port = req.Port.Int64
	}
	if port < 1 || port > 65535 {
		return nil, "", apperr.Invalid("port must be 1–65535")
	}
	database, err := required(req.Database, "database")
	if err != nil {
		return nil, "", err
	}
	user, err := required(req.User, "user")
	if err != nil {
		return nil, "", err
	}
	if strings.ContainsAny(host, ":/ ") {
		return nil, "", apperr.Invalid("host must be a host name or IPv4 address, without a port")
	}
	for field, v := range map[string]string{"host": host, "database": database, "user": user, "password": req.Password.String} {
		if strings.ContainsFunc(v, isControl) {
			return nil, "", apperr.Invalid("%s can't contain control characters", field)
		}
	}
	params := map[string]any{"host": host, "port": port, "database": database, "user": user}
	if kind == "postgresql" {
		schema := strings.TrimSpace(req.Schema.String)
		if schema == "" {
			schema = "public"
		}
		params["schema"] = schema
	}
	return params, req.Password.String, nil
}

func s3Params(req NewConnection) (map[string]any, string, error) {
	params := map[string]any{}
	if e := strings.TrimSpace(req.Endpoint.String); e != "" {
		checked, err := CheckURL(e)
		if err != nil {
			return nil, "", err
		}
		params["endpoint"] = checked
	}
	if r := strings.TrimSpace(req.Region.String); r != "" {
		if strings.ContainsFunc(r, isControl) {
			return nil, "", apperr.Invalid("region can't contain control characters")
		}
		params["region"] = r
	}
	keyID, err := required(req.AccessKeyID, "accessKeyId")
	if err != nil {
		return nil, "", err
	}
	params["accessKeyId"] = keyID
	secret, err := required(req.SecretAccessKey, "secretAccessKey")
	if err != nil {
		return nil, "", err
	}
	return params, secret, nil
}

// probe tests a new connection: a database must accept the login, an S3 endpoint must be an allowed
// address.
func (s *Connections) probe(ctx context.Context, c entities.Connection) error {
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	if c.Kind == "s3" {
		secret, err := s.im.secret(c)
		if err != nil {
			return err
		}
		_, err = s.im.s3Secret(ctx, c, secret)
		return err
	}
	src, err := s.im.attach(ctx, c)
	if err != nil {
		return err
	}
	src.close()
	return nil
}

// Delete deletes the connection, refused while an imported source uses it.
func (s *Connections) Delete(ctx context.Context, access entities.WorkspaceAccess, id int64) error {
	c, err := s.Get(ctx, access, id)
	if err != nil {
		return err
	}
	users, err := s.sources.CountUsingConnection(ctx, c.ID)
	if err != nil {
		return err
	}
	if users > 0 {
		plural := ""
		if users > 1 {
			plural = "s"
		}
		return apperr.Conflict("This connection is used by %d imported source%s; delete those tables first.", users, plural)
	}
	return s.connections.Delete(ctx, c.ID)
}

// Tables lists the tables and views a database connection can see (first 2000), to pick what to import.
func (s *Connections) Tables(ctx context.Context, access entities.WorkspaceAccess, id int64) ([]TableRef, error) {
	c, err := s.withSecret(ctx, access, id)
	if err != nil {
		return nil, err
	}
	var where string
	switch c.Kind {
	case "postgresql":
		where = "table_schema NOT IN ('pg_catalog', 'information_schema')"
	case "mysql":
		database, _ := c.Params["database"].(string)
		where = "table_schema = " + duck.String(database)
	default:
		return nil, apperr.Invalid("Only database connections have tables")
	}
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	src, err := s.im.attach(ctx, c)
	if err != nil {
		return nil, err
	}
	defer src.close()
	rows, err := src.f.Query(ctx, "SELECT table_schema, table_name, table_type FROM information_schema.tables"+
		" WHERE table_catalog = 'src' AND "+where+" ORDER BY 1, 2 LIMIT 2000")
	if err != nil {
		return nil, src.explain(err, "Could not list the tables: ")
	}
	defer func() { _ = rows.Close() }()
	var out []TableRef
	for rows.Next() {
		var t TableRef
		if err := rows.Scan(&t.Schema, &t.Name, &t.Type); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, src.explain(err, "Could not list the tables: ")
	}
	return out, nil
}

func required(v null.String, field string) (string, error) {
	s := strings.TrimSpace(v.String)
	if s == "" {
		return "", apperr.Invalid("%s is required", field)
	}
	return s, nil
}
