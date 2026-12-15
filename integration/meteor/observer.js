import assert from "node:assert/strict";
import { DDP } from "meteor/ddp";
import { Meteor } from "meteor/meteor";
import { Mongo, MongoInternals } from "meteor/mongo";

const items = new Mongo.Collection("reconnect_items");
const runId = process.env.RECONNECT_RUN_ID;
assert.match(runId, /^[0-9a-f]{32}$/);

Meteor.publish("reconnect-items", function () {
  return items.find({ visible: true, runId });
});

Meteor.startup(() => {
  setImmediate(run);
});

async function run() {
  const { MongoClient } = MongoInternals.NpmModules.mongodb.module;
  const writer = new MongoClient(process.env.DIRECT_MONGO_URL);
  const connection = DDP.connect(process.env.ROOT_URL);
  const localItems = new Mongo.Collection("reconnect_items", { connection });
  const control = async (action) => {
    const response = await fetch(process.env.PROXY_CONTROL_URL + "/" + action, {
      method: "POST",
    });
    assert.ok(response.ok, "TCP proxy control failed");
  };
  const waitFor = async (predicate, description) => {
    const deadline = Date.now() + 20000;
    while (Date.now() < deadline) {
      if (await predicate()) return;
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    assert.fail(description);
  };

  const documents = writer.db().collection("reconnect_items");
  const before = `${runId}-before`;
  const during = `${runId}-during`;
  const removed = `${runId}-removed`;
  let status = 0;
  try {
    await documents.insertMany([
      { _id: before, runId, visible: true, value: 1 },
      { _id: removed, runId, visible: true },
    ]);
    const subscription = connection.subscribe("reconnect-items");
    await waitFor(() => subscription.ready(), "DDP subscription did not become ready");
    assert.equal((await localItems.findOneAsync(before))?.value, 1);
    assert.ok(await localItems.findOneAsync(removed));

    // Check Meteor's actual observer because polling can also pass a final-state check.
    const mongoConnection = MongoInternals.defaultRemoteCollectionDriver().mongo;
    const assertNativeObserver = () => {
      const drivers = Object.values(mongoConnection._observeMultiplexers)
        .map((multiplexer) => multiplexer._observeDriver.constructor.name);
      assert.deepEqual(drivers, ["ChangeStreamObserveDriver"]);
    };
    assertNativeObserver();

    await documents.updateOne({ _id: before, runId }, { $set: { value: 2 } });
    await waitFor(async () => (await localItems.findOneAsync(before))?.value === 2,
      "Native observer did not deliver the update before the outage");

    await control("disconnect");
    await documents.updateOne({ _id: before, runId }, { $set: { value: 3 } });
    await documents.insertOne({ _id: during, runId, visible: true });
    await documents.deleteOne({ _id: removed, runId });
    assert.equal(await localItems.findOneAsync(during), undefined);
    assert.ok(connection.status().connected, "The DDP connection closed during the Mongo outage");
    await control("reconnect");

    await waitFor(async () =>
      (await localItems.findOneAsync(before))?.value === 3 &&
      Boolean(await localItems.findOneAsync(during)) &&
      !(await localItems.findOneAsync(removed)),
    "The existing subscription did not catch up after the Mongo connection returned");
    assert.ok(subscription.ready());
    assertNativeObserver();
    console.log("Meteor native change stream reconnect passed");
  } catch (error) {
    console.error(error);
    status = 1;
  } finally {
    connection.disconnect();
    try {
      await documents.deleteMany({ runId, _id: { $in: [before, during, removed] } });
    } catch (error) {
      console.error("Could not remove the reconnect test documents:", error.message);
      status = 1;
    } finally {
      await writer.close();
    }
    process.exit(status);
  }
}
