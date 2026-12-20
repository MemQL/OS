// The build projects these fields from apps.json into the initial bundle.
declare module "memql:routes" {
  type Model = (typeof import("./apps.json"))["default"][number];
  export type Route = Pick<Model, "screen" | "path" | "inventory">;
  const routes: readonly Route[];
  export default routes;
}
