// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package integration

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateListLocalSessions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	admin := collection.Database().Client().Database("admin")
	id := make([]byte, 16)
	_, err := rand.Read(id)
	require.NoError(t, err)
	wireID := primitive.Binary{Subtype: 4, Data: id}
	require.NoError(t, admin.RunCommand(ctx, bson.D{
		{"refreshSessions", bson.A{bson.D{{"id", wireID}}}},
	}).Err())

	type row struct {
		ID struct {
			ID  primitive.Binary
			UID primitive.Binary
		} `bson:"_id"`
		LastUse time.Time `bson:"lastUse"`
	}
	list := func(t *testing.T) []row {
		t.Helper()
		cursor, err := admin.Aggregate(ctx, bson.A{
			bson.M{"$listLocalSessions": bson.M{}},
			bson.M{"$match": bson.M{"_id.id": wireID}},
		}, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []row
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}

	rows := list(t)
	require.Len(t, rows, 1)
	require.Equal(t, wireID, rows[0].ID.ID)
	require.Equal(t, uint8(0), rows[0].ID.UID.Subtype)
	require.Len(t, rows[0].ID.UID.Data, 32)
	require.False(t, rows[0].LastUse.IsZero())

	_, err = collection.Aggregate(ctx, bson.A{bson.M{"$listLocalSessions": bson.M{}}})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(73), commandErr.Code)

	_, err = admin.Aggregate(ctx, bson.A{bson.M{"$documents": bson.A{bson.M{}}}, bson.M{"$listLocalSessions": bson.M{}}})
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(40602), commandErr.Code)

	if !setup.IsMongoDB(t) {
		_, err = admin.Aggregate(ctx, bson.A{bson.M{"$listLocalSessions": bson.M{
			"users": bson.A{bson.M{"user": "someone-else", "db": "admin"}},
		}}})
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, int32(13), commandErr.Code)

		require.NoError(t, admin.RunCommand(ctx, bson.D{
			{"endSessions", bson.A{bson.D{{"id", wireID}}}},
		}).Err())
		require.Empty(t, list(t))
	}
}

func TestAggregateListSessions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsHANA(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("persistent session catalog is unavailable on this backend")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{
		BackendOptions: &setup.BackendOpts{SessionRefreshInterval: 100 * time.Millisecond},
	})
	ctx := s.Ctx
	client := s.Collection.Database().Client()
	catalog := client.Database("config").Collection("system.sessions")
	pipeline := mongo.Pipeline{{{"$listSessions", bson.D{}}}}
	_, err := s.Collection.Aggregate(ctx, pipeline)
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 73, commandErr.Code)
	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$match", bson.D{}}}, pipeline[0]})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 40602, commandErr.Code)
	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$listSessions", false}}})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 14, commandErr.Code)
	cursor, err := catalog.Aggregate(ctx, pipeline)
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	if setup.IsMongoDB(t) {
		return
	}

	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$listSessions", bson.D{{"allUsers", true}}}}})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 13, commandErr.Code)
	others := bson.D{{"users", bson.A{bson.D{{"user", "someone-else"}, {"db", "admin"}}}}}
	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$listSessions", others}}})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 13, commandErr.Code)

	id := make([]byte, 16)
	_, err = rand.Read(id)
	require.NoError(t, err)
	wireID := primitive.Binary{Subtype: 4, Data: id}
	sessions := bson.A{bson.D{{"id", wireID}}}
	admin := client.Database("admin")
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"refreshSessions", sessions}}).Err())
	pipeline = append(pipeline, bson.D{{"$match", bson.D{{"_id.id", wireID}}}})
	list := func() ([]bson.Raw, error) {
		cursor, err := catalog.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
		if err != nil {
			return nil, err
		}
		var rows []bson.Raw
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	require.EventuallyWithT(t, func(t *assert.CollectT) {
		rows, err := list()
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Positive(t, rows[0].Lookup("lastUse").DateTime())
	}, 5*time.Second, 50*time.Millisecond)
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"endSessions", sessions}}).Err())
	require.EventuallyWithT(t, func(t *assert.CollectT) {
		rows, err := list()
		require.NoError(t, err)
		require.Empty(t, rows)
	}, 5*time.Second, 50*time.Millisecond)
}

// TestSessionKillPatterns runs serially because a selector-free pattern clears the registry.
func TestSessionKillPatterns(t *testing.T) {
	if setup.IsMongoDB(t) {
		t.Skip("requires an isolated local session registry")
	}
	ctx, coll := setup.Setup(t)
	admin := coll.Database().Client().Database("admin")
	newID := func() primitive.Binary {
		id := primitive.Binary{Subtype: 4, Data: make([]byte, 16)}
		_, err := rand.Read(id.Data)
		require.NoError(t, err)
		return id
	}
	a, b := newID(), newID()
	refresh := func() {
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"refreshSessions", bson.A{bson.M{"id": a}, bson.M{"id": b}}}}).Err())
	}
	list := func() []bson.M {
		t.Helper()
		cur, err := admin.Aggregate(ctx, bson.A{
			bson.M{"$listLocalSessions": bson.M{}},
			bson.M{"$match": bson.M{"_id.id": bson.M{"$in": bson.A{a, b}}}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	kill := func(patterns ...any) error {
		return admin.RunCommand(ctx, bson.D{{"killAllSessionsByPattern", bson.A(patterns)}}).Err()
	}
	refresh()
	rows := list()
	require.Len(t, rows, 2)
	uid := rows[0]["_id"].(bson.M)["uid"].(primitive.Binary)
	other := primitive.Binary{Data: append([]byte(nil), uid.Data...)}
	other.Data[0] ^= 1
	lsid := bson.M{"id": a, "uid": uid}
	users := bson.A{bson.M{"user": "audit", "db": "admin"}}
	require.NoError(t, kill(bson.M{"lsid": lsid, "users": users}))
	rows = list()
	require.Len(t, rows, 1)
	require.Equal(t, b, rows[0]["_id"].(bson.M)["id"])
	refresh()
	for _, pattern := range []bson.D{
		{{"uid", other}, {"lsid", lsid}}, {{"lsid", lsid}, {"uid", other}},
		{{"uid", other}, {"roles", bson.A{bson.M{"role": "read", "db": "test"}}}},
	} {
		require.NoError(t, kill(pattern))
		require.Len(t, list(), 2)
	}
	for _, bad := range []bson.M{{"roles": "read"}, {"roles": bson.A{bson.M{"role": "read"}}}, {"uid": other, "lsid": false}} {
		require.Error(t, kill(bson.M{}, bad))
		require.Len(t, list(), 2)
	}
	for _, pattern := range []bson.M{
		{"uid": uid}, {}, {"users": users}, {"roles": bson.A{bson.M{"role": "read", "db": "test"}}},
	} {
		refresh()
		require.NoError(t, kill(pattern))
		require.Empty(t, list())
	}
}

func TestSessionListingPrivileges(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM and persistent sessions")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration", SessionRefreshInterval: 100 * time.Millisecond}})
	ctx, db := s.Ctx, s.Collection.Database()
	user := "monitor_" + primitive.NewObjectID().Hex()
	role := bson.M{"db": "admin", "role": "clusterMonitor"}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{}}}).Err())
	defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropUser", user}}).Err()) }()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	admin := client.Database("admin")
	config := client.Database("config").Collection("system.sessions")
	change := func(name string, r any) error {
		return db.RunCommand(ctx, bson.D{{name, user}, {"roles", bson.A{r}}}).Err()
	}
	denied := func(err error) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 13, ce.Code)
	}
	var ids bson.A
	for range 2 {
		id := make([]byte, 16)
		_, err = rand.Read(id)
		require.NoError(t, err)
		wireID := primitive.Binary{Subtype: 4, Data: id}
		ids = append(ids, wireID)
		require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{{"refreshSessions", bson.A{bson.D{{"id", wireID}}}}}).Err())
	}
	list := func(stage string, spec bson.M, extra ...bson.D) (*mongo.Cursor, error) {
		pipeline := mongo.Pipeline{{{stage, spec}}, {{"$match", bson.M{"_id.id": bson.M{"$in": ids}}}}}
		pipeline = append(pipeline, extra...)
		opts := options.Aggregate().SetBatchSize(1)
		if stage == "$listSessions" {
			return config.Aggregate(ctx, pipeline, opts)
		}
		return admin.Aggregate(ctx, pipeline, opts)
	}
	all := bson.M{"allUsers": true}
	selected := bson.M{"users": bson.A{bson.M{"user": "username", "db": "test"}}}
	for _, stage := range []string{"$listLocalSessions", "$listSessions"} {
		_, err = list(stage, all)
		denied(err)
		_, err = list(stage, selected)
		denied(err)
	}
	var ce mongo.CommandError
	require.ErrorAs(t, change("grantRolesToUser", "clusterMonitor"), &ce)
	require.EqualValues(t, 31, ce.Code)
	require.NoError(t, change("grantRolesToUser", role))
	denied(config.FindOne(ctx, bson.M{}).Err())
	denied(client.Database(db.Name()).Collection("items").FindOne(ctx, bson.M{}).Err())
	_, err = config.Aggregate(ctx, mongo.Pipeline{{{"$listSessions", all}}, {{"$unionWith", "private"}}})
	denied(err)
	var info bson.M
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"rolesInfo", "clusterMonitor"}, {"showPrivileges", true}}).Decode(&info))
	monitorActions := bson.A{"getCmdLineOpts", "getDefaultRWConcern", "getLog", "getParameter", "hostInfo", "inprog", "listDatabases", "listSessions", "replSetGetConfig", "replSetGetStatus", "serverStatus"}
	require.Contains(t, info["roles"].(bson.A)[0].(bson.M)["privileges"], bson.M{"resource": bson.M{"cluster": true}, "actions": monitorActions})
	diagnostics := func(manager bool) {
		t.Helper()
		for _, cmd := range []bson.D{{{"getDefaultRWConcern", 1}}, {{"replSetGetConfig", 1}}, {{"replSetGetStatus", 1}}} {
			require.NoError(t, admin.RunCommand(ctx, cmd).Err(), cmd)
		}
		for _, cmd := range []bson.D{{{"getParameter", "*"}}, {{"getCmdLineOpts", 1}}, {{"hostInfo", 1}}, {{"serverStatus", 1}}, {{"listDatabases", 1}, {"authorizedDatabases", false}, {"nameOnly", true}}} {
			err := admin.RunCommand(ctx, cmd).Err()
			if manager {
				denied(err)
			} else {
				require.NoError(t, err, cmd)
			}
		}
		for _, name := range []string{"*", "startupWarnings", "global"} {
			var reply bson.M
			err := admin.RunCommand(ctx, bson.D{{"getLog", name}}).Decode(&reply)
			if manager {
				denied(err)
				continue
			}
			require.NoError(t, err)
			if name == "*" {
				require.Contains(t, reply["names"], "global")
				continue
			}
			lines := reply["log"].(bson.A)
			require.EqualValues(t, len(lines), reply["totalLinesWritten"])
			for _, line := range lines {
				require.NotContains(t, line, user)
				require.NotContains(t, line, "test-pass")
			}
		}
		denied(client.Database(db.Name()).RunCommand(ctx, bson.D{{"getLog", "*"}}).Err())
		denied(client.Database(db.Name()).RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err())
	}
	diagnostics(false)
	var cursors []*mongo.Cursor
	for _, stage := range []string{"$listLocalSessions", "$listSessions"} {
		for _, tc := range []struct {
			spec bson.M
			want int
		}{
			{all, 2}, {selected, 2}, {bson.M{}, 0},
			{bson.M{"users": bson.A{bson.M{"user": "username", "db": "other"}}}, 0},
		} {
			require.EventuallyWithT(t, func(t *assert.CollectT) {
				c, err := list(stage, tc.spec)
				require.NoError(t, err)
				var rows []bson.Raw
				require.NoError(t, c.All(ctx, &rows))
				require.Len(t, rows, tc.want)
			}, 4*time.Second, 100*time.Millisecond)
		}
		facet := func(branch bson.A) bson.D {
			return bson.D{{"$facet", bson.D{
				{"totals", bson.A{bson.M{"$count": "n"}}},
				{"rows", branch},
			}}}
		}
		for _, unsafe := range []any{
			bson.M{"$lookup": bson.M{"from": "private", "pipeline": bson.A{}, "as": "data"}},
			bson.M{"$unionWith": "private"}, bson.M{"$out": "copy"}, bson.M{"$merge": "copy"},
			bson.M{"$listSessions": all}, bson.M{"$currentOp": all},
		} {
			_, err := list(stage, all, facet(bson.A{bson.M{"$limit": 1}, unsafe}))
			denied(err)
		}
		summary, err := list(stage, all, facet(bson.A{
			bson.M{"$redact": "$$KEEP"},
			bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"lastUse": 1}, "output": bson.M{"number": bson.M{"$documentNumber": bson.M{}}}}},
			bson.M{"$sample": bson.M{"size": 1}},
		}))
		require.NoError(t, err)
		var results []struct {
			Totals []struct{ N int }
			Rows   []struct{ Number int }
		}
		require.NoError(t, summary.All(ctx, &results))
		require.Len(t, results, 1)
		require.Len(t, results[0].Totals, 1)
		require.Equal(t, 2, results[0].Totals[0].N)
		require.Len(t, results[0].Rows, 1)
		require.Contains(t, []int{1, 2}, results[0].Rows[0].Number)
		c, err := list(stage, all)
		require.NoError(t, err)
		require.True(t, c.Next(ctx))
		require.NotZero(t, c.ID())
		cursors = append(cursors, c)
	}
	require.NoError(t, change("revokeRolesFromUser", role))
	denied(admin.RunCommand(ctx, bson.D{{"getLog", "*"}}).Err())
	for _, c := range cursors {
		require.False(t, c.Next(ctx))
		denied(c.Err())
		_ = c.Close(ctx)
	}
	require.ErrorAs(t, change("grantRolesToUser", "clusterAdmin"), &ce)
	require.EqualValues(t, 31, ce.Code)
	combined := bson.M{"db": "admin", "role": "clusterAdmin"}
	require.NoError(t, change("grantRolesToUser", combined))
	diagnostics(false)
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"killAllSessions", bson.A{bson.M{"user": "absent", "db": "test"}}}}).Err())
	denied(config.FindOne(ctx, bson.M{}).Err())
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"listDatabases", 1}, {"authorizedDatabases", false}, {"nameOnly", true}}).Err())
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"rolesInfo", "clusterAdmin"}, {"showPrivileges", true}}).Decode(&info))
	def := info["roles"].(bson.A)[0].(bson.M)
	require.Empty(t, def["roles"])
	want := bson.A{bson.M{"resource": bson.M{"cluster": true}, "actions": bson.A{"getCmdLineOpts", "getDefaultRWConcern", "getLog", "getParameter", "hostInfo", "inprog", "killAnyCursor", "killAnySession", "killop", "listDatabases", "listSessions", "replSetGetConfig", "replSetGetStatus", "serverStatus"}}}
	stats := bson.M{"resource": bson.M{"db": "", "collection": ""}, "actions": bson.A{"collStats", "dbStats", "indexStats"}}
	want = append(want, stats)
	require.Equal(t, want, def["privileges"])
	var status bson.M
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}}).Decode(&status))
	require.Equal(t, want, status["authInfo"].(bson.M)["authenticatedUserPrivileges"])
	c, err := list("$listSessions", all)
	require.NoError(t, err)
	require.True(t, c.Next(ctx))
	require.NoError(t, change("revokeRolesFromUser", combined))
	denied(admin.RunCommand(ctx, bson.D{{"getLog", "global"}}).Err())
	require.False(t, c.Next(ctx))
	denied(c.Err())
	denied(admin.RunCommand(ctx, bson.D{{"listDatabases", 1}, {"authorizedDatabases", false}}).Err())
	denied(admin.RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err())
	manager := bson.M{"role": "clusterManager", "db": "admin"}
	require.NoError(t, change("grantRolesToUser", manager))
	diagnostics(true)
	denied(admin.RunCommand(ctx, bson.D{{"currentOp", 1}}).Err())
	denied(client.Database("admin").Collection("items").FindOne(ctx, bson.M{}).Err())
	c, err = list("$listLocalSessions", all)
	require.NoError(t, err)
	require.True(t, c.Next(ctx))
	require.NoError(t, c.Close(ctx))
	require.NoError(t, change("grantRolesToUser", role))
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}}).Decode(&status))
	require.Equal(t, bson.A{bson.M{"resource": bson.M{"cluster": true}, "actions": monitorActions}, stats}, status["authInfo"].(bson.M)["authenticatedUserPrivileges"])
	require.NoError(t, change("revokeRolesFromUser", role))
	denied(admin.RunCommand(ctx, bson.D{{"getLog", "*"}}).Err())
	global := bson.M{"role": "readAnyDatabase", "db": "admin"}
	require.NoError(t, change("grantRolesToUser", global))
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}}).Decode(&status))
	var cluster []bson.M
	for _, v := range status["authInfo"].(bson.M)["authenticatedUserPrivileges"].(bson.A) {
		priv := v.(bson.M)
		if priv["resource"].(bson.M)["cluster"] == true {
			cluster = append(cluster, priv)
		}
	}
	require.Len(t, cluster, 1)
	require.Equal(t, bson.A{"getDefaultRWConcern", "listDatabases", "listSessions", "replSetGetConfig", "replSetGetStatus"}, cluster[0]["actions"])
	require.NoError(t, change("revokeRolesFromUser", global))
	require.NoError(t, change("revokeRolesFromUser", manager))
	denied(admin.RunCommand(ctx, bson.D{{"replSetGetStatus", 1}}).Err())
}

// TestSessionKillPrivileges checks cross-user selection on an isolated registry.
func TestSessionKillPrivileges(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, db := s.Ctx, s.Collection.Database()
	connect := func(user string) *mongo.Database {
		require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{}}}).Err())
		t.Cleanup(func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropUser", user}}).Err()) })
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, client.Disconnect(ctx)) })
		return client.Database("admin")
	}
	operator, target := connect("operator"), connect("target")
	newID := func() primitive.Binary {
		id := primitive.Binary{Subtype: 4, Data: make([]byte, 16)}
		_, err := rand.Read(id.Data)
		require.NoError(t, err)
		return id
	}
	a, b := newID(), newID()
	refresh := func() {
		require.NoError(t, target.RunCommand(ctx, bson.D{{"refreshSessions", bson.A{bson.M{"id": a}, bson.M{"id": b}}}}).Err())
	}
	list := func(owner *mongo.Database) []bson.M {
		cur, err := owner.Aggregate(ctx, bson.A{bson.M{"$listLocalSessions": bson.M{}}, bson.M{"$match": bson.M{"_id.id": bson.M{"$in": bson.A{a, b}}}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	denied := func(err error) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 13, ce.Code)
	}
	setRole := func(name string) {
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", "operator"}, {"roles", bson.A{bson.M{"role": name, "db": "admin"}}}}).Err())
	}
	refresh()
	rows := list(target)
	require.Len(t, rows, 2)
	uid := rows[0]["_id"].(bson.M)["uid"]
	one := bson.M{"lsid": bson.M{"uid": uid, "id": a}}
	pattern := func(spec ...any) error {
		return operator.RunCommand(ctx, bson.D{{"killAllSessionsByPattern", bson.A(spec)}}).Err()
	}
	named := bson.D{{"killAllSessions", bson.A{bson.M{"user": "target", "db": db.Name()}}}}
	for _, role := range []string{"hostManager", "clusterAdmin"} {
		setRole("clusterMonitor")
		denied(operator.RunCommand(ctx, named).Err())
		denied(pattern(one))
		setRole(role)
		// UUIDs are scoped by owner, including for privileged callers.
		own := bson.A{bson.M{"id": a}}
		require.NoError(t, operator.RunCommand(ctx, bson.D{{"refreshSessions", own}}).Err())
		require.NoError(t, operator.RunCommand(ctx, bson.D{{"killSessions", own}}).Err())
		require.Empty(t, list(operator))
		require.Len(t, list(target), 2)
		require.NoError(t, operator.RunCommand(ctx, bson.D{{"refreshSessions", own}}).Err())
		denied(operator.Client().Database(db.Name()).RunCommand(ctx, named).Err())
		for _, key := range []string{"users", "roles"} {
			denied(pattern(one, bson.M{key: bson.A{}}))
		}
		require.Error(t, pattern(one, bson.M{"uid": "bad"}))
		require.Len(t, list(target), 2)
		require.NoError(t, pattern(one))
		rows = list(target)
		require.Len(t, rows, 1)
		require.Equal(t, b, rows[0]["_id"].(bson.M)["id"])
		require.NoError(t, operator.RunCommand(ctx, named).Err())
		require.Empty(t, list(target))
		require.Len(t, list(operator), 1)
		refresh()
		require.NoError(t, pattern(bson.M{"uid": uid}))
		require.Empty(t, list(target))
		require.Len(t, list(operator), 1)
		refresh()
		setRole("clusterManager")
		denied(pattern(bson.M{"uid": uid}))
		denied(operator.RunCommand(ctx, named).Err())
		require.Len(t, list(target), 2)
	}
}
