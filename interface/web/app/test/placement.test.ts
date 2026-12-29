import { ok, same, test } from "./harness";
import { fakeApi, fakePorts, rows, settled } from "./fakes";
import { generatedRuntime } from "../src/flow/load-generated";
import { generatedFlow } from "../src/flow/generated";
import { PAUSE_MS } from "../src/flow/gate";
import { show } from "../src/flow/flow";
import { plain } from "../src/draw/plain/plain";
import { stage, unstage, viewOf } from "./fixtures";
import apps from "../src/builtin/apps.json";

for (const width of [375,1120]) test("private placement from an empty inventory at " + width,async()=>{
  const clock=fakePorts().clock;
  const writes:Record<string,string|number>[]=[];
  let allow=true;
  const api=fakeApi({
    myAccounts:()=>rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
    deployableInventory:()=>rows({records:[],canRegister:true}),
    deployableSource:()=>rows({connections:[],canPlace:allow}),
    deployablePlacement:args=>{
      if (args.operation) {
        writes.push(args);
        return rows({id:"placements",applied:args.operation});
      }
      const record=args.selection ? {id:"place.1",label:"Place only docs",note:"Existing website stays unchanged."} :
        {id:"sample",label:"Sample repository",note:"Choose a placement."};
      return rows({id:"placements",section:"placements",hostname:"Package",revision:"approved",records:[record]});
    }
  });
  const flow=generatedFlow(generatedRuntime,apps[0]!,api,{openHome(){},signOut(){}},{clock});
  await settled();
  const host=stage(width);
  const drawing=show(plain,host,viewOf("deployables/sites",0,"quiet","neutral"),flow);
  const click=async(action:string,item?:string)=>{
    clock.advance(PAUSE_MS);
    const selector=item?'[data-item="'+item+'"] [data-item-action="'+action+'"]':'[data-action="'+action+'"]';
    const button=host.querySelector<HTMLButtonElement>(selector);
    ok(button,"missing action "+selector);
    button.click();
    await settled();
    ok(host.scrollWidth<=host.clientWidth,"fit at width "+width);
  };
  try {
    await click("register");
    await click("place");
    await click("choose","sample");
    await click("choose","place.1");
    same(flow.state().step,"review","confirmation");
    await click("cancel");
    same(writes,[],"review only");
    await click("choose","place.1");
    await click("apply");
    same(writes,[{accountId:"self",selection:"sample",operation:"place.1",revision:"approved"}],"exact private review");
    same(flow.state().step,"section","fresh readback");
    await click("parent");
    allow=false;
    await click("parent");
    same(flow.state().step,"inventory","back to inventory");
    await click("register");
    ok(flow.state().off?.includes("place"),"permission lost");
    ok(!api.calls.some(q=>q.includes("siteId")),"no dummy website or direct mutation");
  } finally {drawing.destroy();flow.dispose?.();unstage()}
});

test("whoever only connects repositories reaches those without a website, and no page of a website",async()=>{
  const clock=fakePorts().clock;
  const api=fakeApi({
    myAccounts:()=>rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
    deployableInventory:()=>rows({records:[{id:"web",label:"web.example.test",note:"",sections:["sourceConnection"]}],onlyParts:true,canRegister:true}),
    deployableSource:()=>rows({connections:[],canConnect:true}),
    deployablePlacement:()=>rows({id:"placements",section:"placements",hostname:"Package",revision:"r1",records:[{id:"alone",label:"alone",note:"Connect this repository again"}]})
  });
  const flow=generatedFlow(generatedRuntime,apps[0]!,api,{openHome(){},signOut(){}},{clock});
  await settled();
  const host=stage(1120);
  const drawing=show(plain,host,viewOf("deployables/sites",0,"quiet","neutral"),flow);
  const click=async(action:string)=>{
    clock.advance(PAUSE_MS);
    const button=host.querySelector<HTMLButtonElement>('[data-action="'+action+'"]');
    ok(button,"missing action "+action);
    button.click();
    await settled();
  };
  try {
    ok(host.querySelector('[data-item="web"]'),"the website is listed");
    ok(!host.querySelector('[data-item-action="inspect"]') && !host.querySelector('[data-item-action="traffic"]'),"a page that refuses them");
    await click("register");
    await click("place");
    ok(host.querySelector('[data-item="alone"] [data-item-action="choose"]'),"the repository without a website");
  } finally {drawing.destroy();flow.dispose?.();unstage()}
});
