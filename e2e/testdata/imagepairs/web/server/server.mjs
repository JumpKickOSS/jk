import http from "node:http";
const api = process.env.API_URL ?? "http://api:8080";
http
  .createServer(async (_, res) => {
    const r = await fetch(`${api}/api/hello`);
    res.end(`<p>the shop: ${await r.text()}</p>\n`);
  })
  .listen(process.env.PORT);
