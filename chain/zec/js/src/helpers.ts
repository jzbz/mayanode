export function getZcashRpcUrl(): string {
  const host = process.env.ZCASHD_HOST || "localhost";
  const port = process.env.ZCASHD_PORT || "18232";
  return `http://${host}:${port}`;
}
