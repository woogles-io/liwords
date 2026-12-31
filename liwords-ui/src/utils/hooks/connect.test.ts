import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  BroadcastService,
  GetBroadcastRequestSchema,
} from "../../gen/api/proto/broadcast_service/broadcast_service_pb";
import { binaryTransport, transport } from "./connect";

const answer = (body: string, status: number, type: string) =>
  vi.stubGlobal("fetch", async () => {
    return new Response(body, { status, headers: { "content-type": type } });
  });

const codeOf = (t: typeof transport) =>
  createClient(BroadcastService, t)
    .getBroadcast(create(GetBroadcastRequestSchema, { slug: "x" }))
    .then(
      () => undefined,
      (e) => ConnectError.from(e).code,
    );

afterEach(() => vi.unstubAllGlobals());

it("reads the app's page as an API answer of not found", async () => {
  answer("<!doctype html>", 200, "text/html");
  expect(await codeOf(transport)).toBe(Code.NotFound);
  expect(await codeOf(binaryTransport)).toBe(Code.NotFound);
});

it("leaves other answers alone", async () => {
  answer("<html>", 503, "text/html");
  expect(await codeOf(transport)).toBe(Code.Unavailable);
  answer("{}", 200, "application/json");
  expect(await codeOf(transport)).toBeUndefined();
});
