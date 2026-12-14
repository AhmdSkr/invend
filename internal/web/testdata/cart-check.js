// Run by node from a Go test (cart_script_test.go) with the path of a script,
// such as cart.js, as its argument. It reads a list of jobs, {"fn": name, "args": [...]}, from
// standard input, runs each on the script's figures and writes the list
// of results as JSON. A whole number too big for a JSON number goes in and out
// as {"big": "123"} in, and as a string out.
const fs = require("fs");

const cart = require(process.argv[2]);
const jobs = JSON.parse(fs.readFileSync(0, "utf8"), (key, value) =>
  value && typeof value === "object" && !Array.isArray(value) && typeof value.big === "string" ? BigInt(value.big) : value);
const results = jobs.map((job) => cart[job.fn](...job.args));
process.stdout.write(JSON.stringify(results, (key, value) => (typeof value === "bigint" ? value.toString() : value)));
