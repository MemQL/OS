// The build projects these fields from apps.json into the initial bundle.
declare module "memql:routes" {
  type Model = (typeof import("./apps.json"))["default"][number];
  export type Route = Pick<Model, "screen" | "path" | "inventory">;
  type Form = Model["forms"][number];
  type Input = Pick<Form["fields"][number], "id" | "argument" | "label" | "kind" | "required" | "validation">;
  export type RequestForm = Pick<Form, "sections" | "operations"> & {fields: Input[]};
  const routes: readonly (Route & {
    change: string;
    sections: Pick<Model["sections"][number], "id" | "detail">[];
    forms: RequestForm[];
  })[];
  export default routes;
}
