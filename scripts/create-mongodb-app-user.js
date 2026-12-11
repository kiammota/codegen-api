const username = process.env.MONGODB_APP_USERNAME;
const password = process.env.MONGODB_APP_PASSWORD;

if (!username || !password) {
  throw new Error("MONGODB_APP_USERNAME and MONGODB_APP_PASSWORD must be set");
}

db.getSiblingDB("codegen-codes").createUser({
  user: username,
  pwd: password,
  roles: [{ role: "readWrite", db: "codegen-codes" }],
});
