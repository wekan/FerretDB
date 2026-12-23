#!/usr/bin/env bash
# Compare change-stream authorization and resumption against isolated MongoDB replicas.
set -euo pipefail
for version in 8.0 9.0; do
  echo "Testing MongoDB $version"
  docker run --pull=never --rm -i --network none --tmpfs /replicas:size=2g \
    --entrypoint bash "mongo:$version" -se <<'REPLICA'
set -eu
cd /replicas
umask 077
openssl rand -base64 48 > key
for port in 27017 27018 27019; do
  mkdir "$port"
  mongod --fork --bind_ip 127.0.0.1 --port "$port" --dbpath "$port" --logpath "$port/log" \
    --replSet rs --keyFile /replicas/key --wiredTigerCacheSizeGB 0.25 --oplogSize 50 >/dev/null
done
mongosh --quiet --eval '
rs.initiate({_id:"rs",members:[27017,27018,27019].map((p,i)=>({_id:i,host:"localhost:"+p}))})
'
# Discover the elected primary instead of assuming port 27017 won.
uri='localhost:27017,localhost:27018,localhost:27019/admin?replicaSet=rs&serverSelectionTimeoutMS=45000'
mongosh --quiet "mongodb://$uri" --eval '
db.createUser({user:"tester",pwd:"local-test",roles:["root"]})
'
admin() { mongosh --quiet "mongodb://tester:local-test@$uri" --eval "$1"; }
reader() { mongosh --quiet "mongodb://observer:local-test@$uri" --eval "$1"; }
admin '
db.createRole({role:"watch",roles:[],privileges:[{resource:{db:"",collection:""},actions:["find","changeStream"]}]})
db.createUser({user:"observer",pwd:"local-test",roles:["watch"]})
db.getSiblingDB("sales").orders.insertOne({_id:0})
'
reader '
const cmd={aggregate:1,pipeline:[{$changeStream:{allChangesForCluster:true}},{$match:{"ns.db":"sales","ns.coll":"orders"}}],cursor:{batchSize:0}}
const id=db.runCommand(cmd).cursor.id
const more={getMore:id,collection:"$cmd.aggregate",maxTimeMS:20000,comment:"pending-watch"}
const batch=db.runCommand(more).cursor.nextBatch
if(batch.length!==1)throw Error("unexpected batch "+EJSON.stringify(batch))
if(batch[0].documentKey._id!==1)throw Error("unexpected batch "+EJSON.stringify(batch))
require("fs").writeFileSync("token",EJSON.stringify(batch[0]._id))
for(const command of [more,cmd]){
  try{db.runCommand(command);throw Error("expected unauthorized")}catch(e){if(e.code!==13)throw e}
}
' &
watcher=$!
admin '
const deadline=Date.now()+15000
const pending = {"command.comment":"pending-watch","command.getMore":{$exists:true}}
while (!db.currentOp(pending).inprog.length) {
  if (Date.now() > deadline) throw Error("waiting for getMore")
  sleep(100)
}
db.revokePrivilegesFromRole("watch",[{resource:{db:"",collection:""},actions:["changeStream"]}])
db.getSiblingDB("sales").orders.insertOne({_id:1})
'
wait "$watcher"
admin '
const before=db.hello().primary
db.grantPrivilegesToRole("watch",[{resource:{db:"",collection:""},actions:["changeStream"]}])
db.runCommand({replSetStepDown:60,secondaryCatchUpPeriodSecs:15})
const deadline=Date.now()+45000
while (db.hello().primary === before || !db.hello().isWritablePrimary) {
  if (Date.now() > deadline) throw Error("new primary")
  sleep(100)
}
db.getSiblingDB("sales").orders.insertOne({_id:2})
'
reader '
const resumeAfter=EJSON.parse(require("fs").readFileSync("token","utf8"))
const cursor=db.runCommand({aggregate:1,pipeline:[{$changeStream:{allChangesForCluster:true,resumeAfter}},{$match:{"ns.db":"sales","ns.coll":"orders"}}],cursor:{batchSize:0}}).cursor
const batch=db.runCommand({getMore:cursor.id,collection:"$cmd.aggregate",maxTimeMS:5000}).cursor.nextBatch
if(batch.length!==1)throw Error("unexpected batch "+EJSON.stringify(batch))
if(batch[0].documentKey._id!==2)throw Error("unexpected batch "+EJSON.stringify(batch))
print("Deployment stream resumed on new primary")
'
REPLICA
done
