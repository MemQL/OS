import {Pilot} from "../src/flow/measurement";
import { test, same } from "./harness";
import { fakeApi, fakePorts, rows, settled } from "./fakes";
import * as generated from "../src/flow/generated";
import { GENERATED_STEPS, generatedRuntime } from "../src/flow/load-generated";
import { PAUSE_MS } from "../src/flow/gate";
import apps from "../src/builtin/apps.json";

const generatedFlow = generated.generatedFlow.bind(undefined, generatedRuntime);

test("generated app rechecks scope and clears records on refusal", async () => {
  const clock = fakePorts().clock;
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "one", label: "Example", note: "live" }] }),
    deployableDetails: rows({ id: "one", hostname: "example.test", status: "live", credentialId: "excluded" }),
    deployableHealth: rows({ id: "one", coverage: "Partial", summary: { windows: [{ interval: "day", totals: [], measures: [] }] } }),
  });
  const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  same(flow.state().step, "inventory", "list");
  clock.advance(PAUSE_MS);
  await flow.act("inspect", {}, "other");
  same(api.calls.length, 2, "unknown id ignored");
  await flow.act("inspect", {}, "one");
  same(flow.state().facts, { hostname: "example.test", status: "live" }, "declared fields only");
  clock.advance(PAUSE_MS);
  await flow.act("measure");
  same(flow.state().step, "statistics", "statistics");
  same(flow.state().pieces?.figures, { period: "day", rememberPeriod: true, periods: [{ id: "day", counters: [], series: [] }] }, "window adapter");
  same(flow.state().facts, { coverage: "Partial" }, "coverage");
  api.call = async () => ({ kind: "refused", code: "PermissionDenied", reference: "" });
  clock.advance(PAUSE_MS);
  await flow.act("reload");
  same(flow.state().step, "problem", "revoked");
  same(flow.state().facts, {}, "revocation dropped facts");
  same(flow.state().pieces, {}, "revocation dropped figures");
  same(flow.state().items, [], "revocation dropped records");
});

test("generated sections bind confirmations to the reviewed action and never retry a write", async () => {
  const clock = fakePorts().clock;
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "one", label: "Store" }] }),
    deployableDetails: rows({ id: "one", hostname: "shop.example", sections: ["release", "undeclared"] }),
    deployableSection: rows({
      id: "one",
      section: "release",
      revision: "r1",
      records: [{ id: "pause", label: "Take offline", note: "Visitors will lose access." }],
    }),
    deployableChange: rows({ id: "one", applied: "pause" }),
  });
  const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  async function act(action: string, item?: string) {
    clock.advance(PAUSE_MS);
    await flow.act(action, {}, item);
  }
  await act("inspect", "one");
  same(
    flow.state().items?.map((x) => x.id),
    ["release"],
    "only authorized described sections",
  );
  await act("explore", "release");
  await act("choose", "other");
  same(flow.state().step, "section", "ignore invented operation");
  await act("choose", "pause");
  same(flow.state().step, "review", "confirmation required");
  await act("cancel");
  same(flow.state().step, "section", "no write on cancel");
  await act("choose", "pause");
  await act("apply");
  await act("apply");
  same(flow.state().step, "details", "reread after change");
  const writes = api.calls.filter((x) => x.startsWith("builtin deployableChange("));
  same(writes.length, 1, "once");
  same(
    writes[0],
    'builtin deployableChange(accountId: "self", siteId: "one", section: "release", operation: "pause", revision: "r1")',
    "reviewed revision",
  );
});

test("generated editor carries only reviewed public settings", async () => {
  const clock = fakePorts().clock;
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "one", label: "Store" }] }),
    deployableDetails: rows({ id: "one", sections: ["settings"] }),
    deployableSection: rows({
      id: "one",
      section: "settings",
      revision: "r1",
      records: [{ id: "configure", label: "Set public value", note: "Published immediately" }],
    }),
    deployableChange: rows({ id: "one", applied: "configure" }),
  });
  const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  async function act(action: string, item?: string, values: Record<string, string> = {}) {
    clock.advance(PAUSE_MS);
    await flow.act(action, values, item);
  }
  await act("inspect", "one");
  await act("explore", "settings");
  await act("choose", "configure");
  same(flow.state().step, "edit", "edit first");
  await act("prepare", undefined, { field: "bad key", entry: "bad value" });
  same(flow.state().step, "edit", "invalid value");
  await act("prepare", undefined, { field: "theme", entry: "dark" });
  same(flow.state().step, "review", "review before writing");
  await act("apply", undefined, { entry: "other" });
  same(
    api.calls.filter((x) => x.startsWith("builtin deployableChange(")),
    [
      'builtin deployableChange(accountId: "self", siteId: "one", section: "settings", operation: "configure", revision: "r1", field: "theme", entry: "dark")',
    ],
    "bound inputs",
  );
});

test("audience period drives rankings, refuses invented categories and clears after revocation",async()=>{
 const clock=fakePorts().clock;
 const window=(interval:string,count:number)=>({interval,totals:[],measures:[{points:[{at:"Now",value:count}]}],ranks:{pages:[{label:"/",count,trend:[count]}],devices:[{label:"Tablet",count:1}]}});
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"}]}),deployableDetails:rows({id:"one"}),deployableHealth:rows({id:"one",summary:{windows:[window("day",3),window("week",8)]}})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();clock.advance(PAUSE_MS);await flow.act("inspect",{},"one");clock.advance(PAUSE_MS);await flow.act("measure");clock.advance(PAUSE_MS);
 await flow.act("audience");
 same(flow.state().step,"audience","open");
 same(flow.state().items?.[0]?.note,"8","seven days by default");
 await flow.act("selectPeriod",{period:"day"});
 same(flow.state().items?.[0]?.note,"3","daily views");
 await flow.act("selectPeriod",{period:"week"});
 same(flow.state().items?.[0]?.note,"8","weekly views");
 await flow.act("drill",{},"999");same(flow.state().step,"audience","ignore forged row");
 await flow.act("drill",{},"1");same(flow.state().step,"trend","open trend");
 same(flow.state().facts?.result,"/","selected page");
 clock.advance(PAUSE_MS);
 await flow.act("breakdowns");same(flow.state().items?.[0]?.note,"8","keep the period");
 await flow.act("selectDimension",{dimension:"devices"});
 same(flow.state().items?.[0]?.label,"Tablet","devices");
 await flow.act("selectDimension",{dimension:"secret"});
 same(flow.state().items?.[0]?.label,"Tablet","unknown ignored");
 api.call=async()=>({kind:"refused",code:"PermissionDenied",reference:""});
 clock.advance(PAUSE_MS);await flow.act("reload");same(flow.state().items,[],"clear");
});

test("history follows only a server-provided anchor, then returns to the first page",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"}]}),deployableDetails:rows({id:"one",sections:["history"]}),deployableSection:rows({id:"one",section:"history",revision:"first",next:"abc",records:[{id:"abc",label:"Build",note:"Ready"}]})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();clock.advance(PAUSE_MS);await flow.act("inspect",{},"one");clock.advance(PAUSE_MS);await flow.act("explore",{},"history");
 same(flow.state().items?.at(-1)?.off,["choose","newest"],"only the offered page action");
 const call=api.call.bind(api);const anchors:string[]=[];
 api.call=async(op,args)=>{if(op==="deployableSection")anchors.push(String(args?.after??""));return call(op,args)};
 clock.advance(PAUSE_MS);await flow.act("older",{after:"forged"});clock.advance(PAUSE_MS);await flow.act("newest");
 same(anchors,["abc",""],"server anchor");
});

test("audience shows the previous period in a breakdown only for the same observed value",async()=>{
 const clock=fakePorts().clock;
 const window={interval:"day",totals:[],measures:[{points:[{at:"Today",value:4}],before:[{at:"Yesterday",value:3}]}],ranks:{pages:[{label:"/",count:4,trend:[4],before:[3]}]}};
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"}]}),deployableDetails:rows({id:"one"}),deployableHealth:rows({id:"one",summary:{windows:[window]}})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();clock.advance(PAUSE_MS);await flow.act("inspect",{},"one");clock.advance(PAUSE_MS);await flow.act("measure");clock.advance(PAUSE_MS);
 await flow.act("audience"); await flow.act("drill",{},"1");
 const chart=flow.state().pieces?.figures as {periods:{series:{before?:unknown}[];counters:{before?:number}[]}[]};
 same(chart.periods[0]?.series[0]?.before,[{at:"Yesterday",value:3}],"aligned previous series");
 same(chart.periods[0]?.counters[0]?.before,3,"previous total");
});

test("page rankings only follow an offered cursor and check the active account on every read",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"}]}),deployableDetails:rows({id:"one"})});
 const call=api.call.bind(api);
 const seen:string[]=[];
 const key="day.99.0123456789abcdef";
 api.call=async(op,args)=>{
  if(op!=="deployableHealth")return call(op,args);
  const after=String(args?.after??"");
  if(args?.metric==="visitors")seen.push(after);
  return rows({id:"one",summary:{windows:[{interval:"day",totals:[],measures:[],pageStart:after?99:0,pageTotal:112,nextPages:after?"":key,ranks:{pages:[{label:after?"/cart":"Other pages",count:13}]}}]}});
 };
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();clock.advance(PAUSE_MS);await flow.act("inspect",{},"one");clock.advance(PAUSE_MS);await flow.act("measure");clock.advance(PAUSE_MS);
 await flow.act("audience");clock.advance(PAUSE_MS);
 await flow.act("pagesnext",{after:"forged"},"invalid");
 same(seen,[""],"reject unoffered navigation");
 await flow.act("pagesnext",{after:"forged"},":ranks");
 same(seen,["",key],"only server anchor");
 same(flow.state().items?.[0]?.label,"/cart","tail visible");
 clock.advance(PAUSE_MS);
 await flow.act("pagesfirst",{},":ranks");
 same(seen,["",key,""],"first page");
 clock.advance(PAUSE_MS);
 api.call=async()=>({kind:"refused",code:"PermissionDenied",reference:""});
 await flow.act("pagesnext",{},":ranks");
 same(flow.state().items,[],"clear after revocation");
});

test("a generated review queue pages and binds a decision to the inspected record",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"web",label:"Site"}]}),deployableDetails:rows({id:"web",sections:["applications"]}),deployableSection:rows({id:"web",section:"applications",revision:"v1",next:"lead",records:[{id:"lead",label:"Submission",note:"Pending"}]})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 async function act(name:string,item?:string){clock.advance(PAUSE_MS);await flow.act(name,{},item)}
 await act("inspect","web");await act("explore","applications");await act("older",":pages");
 same(api.calls.at(-1)?.includes('after: "lead"'),true,"queue paging");
 const previous=api.call;
 api.call=async(name,args)=>name==="deployableSection" && args?.selection==="lead"?rows({id:"web",section:"applications",revision:"v2",records:[{id:"reject",label:"Reject",note:"Final"}]}):previous(name,args);
 await act("choose","lead");await act("choose","reject");
 same(flow.state().step,"review","requires confirmation");
 await act("apply");
 same(api.calls.some(call=>call.includes('selection: "lead", operation: "reject", revision: "v2"')),true,"bound decision");
});

test("generated action groups require an offered reason before confirmation",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"web",label:"Site"}]}),deployableDetails:rows({id:"web",sections:["reviews"]}),deployableSection:rows({id:"web",section:"reviews",revision:"v1",records:[{id:"one",label:"Sample",note:"Waiting"}]})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 async function act(name:string,item?:string){clock.advance(PAUSE_MS);await flow.act(name,{},item)}
 await act("inspect","web");await act("explore","reviews");
 const previous=api.call;
 api.call=async(name,args)=>name==="deployableSection" && args?.selection==="one"?rows({id:"web",section:"reviews",revision:"v2",records:[{id:"declineReview.profanity",label:"Decline · profanity",note:"Record only"},{id:"publishReview",label:"Publish",note:"Publish"}]}):previous(name,args);
 await act("choose","one");
 same(flow.state().items?.map(i=>i.id),[":group.declineReview","publishReview"],"group by declaration");
 await act("choose",":group.declineReview");
 await act("choose","publishReview");
 same(flow.state().step,"section","hidden action unavailable");
 await act("parent");
 same(flow.state().items?.[0]?.id,":group.declineReview","return to same detail");
 await act("choose",":group.declineReview");
 await act("choose","declineReview.profanity");
 same(flow.state().step,"review","confirm the reason");
 await act("apply");
 same(api.calls.some(call=>call.includes('selection: "one", operation: "declineReview.profanity", revision: "v2"')),true,"scoped decision");
});

test("generated statistics keep the selected comparison, automatically refresh and stop on exit",async()=>{
 const clock=fakePorts().clock;
 const window=(interval:string)=>({interval,totals:[{id:"errors",label:"Errors",value:1,before:0}],measures:[{id:"errors",label:"Errors",points:[{at:"Fri",value:1}],before:[{at:"Thu",value:0}]}],start:"2026-12-12T00:00:00Z",through:"2026-12-18T11:23:00Z",previousStart:"2026-12-05T00:00:00Z",previousEnd:"2026-12-11T23:59:59Z"});
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"}]}),deployableDetails:rows({id:"one"}),deployableHealth:rows({id:"one",summary:{windows:[window("day"),window("week")]}})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 clock.advance(PAUSE_MS);await flow.act("inspect",{},"one");
 clock.advance(PAUSE_MS);await flow.act("measure");
 same((flow.state().pieces?.figures as {period:string}).period,"week","default to seven days");
 same(flow.state().facts?.comparison?.includes("05 Dec 2026"),true,"shows the previous dates");
 clock.advance(PAUSE_MS);await flow.act("selectCounter",{counter:"errors"});
 same(flow.state().values.metric,"errors","health tile drives the measure");
 await flow.act("selectPeriod",{period:"day"});
 const calls=api.calls.length;
 clock.advance(299999);await settled();same(api.calls.length,calls,"not yet");
 clock.advance(1);await settled();same(api.calls.length,calls+2,"scope plus one refresh");
 same(flow.state().values.metric,"errors","retains selection");
 clock.advance(PAUSE_MS);await flow.act("record");
 const stopped=api.calls.length;clock.advance(910000);await settled();
 same(api.calls.length,stopped,"no background reads on details");
});

test("the account overview shows only declared sites and keeps missing data separate from zero",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"},{id:"two",label:"Second"}],summary:{windows:[{interval:"week",totals:[{id:"visitors",value:2}],measures:[],ranks:{sites:[{label:"other",count:90},{label:"one",count:2}]}}]}})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();clock.advance(PAUSE_MS);
 await flow.act("selectOverview",{overview:"visitors"});
 same(flow.state().items?.map(r=>[r.label,r.note]),[["Site","2 visitors"],["Second","No observations"]],"restricted ranking");
 same((flow.state().pieces?.figures as {period:string}).period,"week","account chart");
});

test("account rankings compare only complete visitor history and recheck on return",async()=>{
 const clock=fakePorts().clock;
 const prior=[{at:"2026-02-01T00:00:00Z",value:2}];
 const rank={count:3,trend:[3],before:[2]};
 const week={interval:"week",comparable:true,totals:[{id:"views",value:9}],
   measures:[{id:"views",label:"Page views",points:[{at:"2026-02-08T00:00:00Z",value:9}],before:prior}],
   ranks:{sites:[{...rank,label:"1",count:9,trend:[9]}],"source-visitors":[{...rank,label:"Direct"}],countries:[{...rank,label:"US"}]}};
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
   deployableInventory:rows({records:[{id:"1",label:"Website"}],summary:{windows:[week,{...week,interval:"day",comparable:false}]}})});
 const f=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();clock.advance(PAUSE_MS);
 await f.act("selectOverview",{overview:"views"});
 same(f.state().items?.[0]?.marks,["Previously 2"],"matching site only");
 same(f.state().items?.[0]?.note,"9 page views","selected unit");
 await f.act("filterSites",{filter:"source-visitors"});
 const row=f.state().items?.[0];
 same([row?.label,row?.marks],["Direct",["visitors","Previously 2"]],"sources stay in visitor units");
 const n=api.calls.length;
 await f.act("inspect",{},"1");await f.act("traffic",{},"1");
 same(api.calls.length,n,"rank indices cannot open a site");
 await f.act("drill",{},"1");
 same(f.state().step,"trend","open trend");
 same(f.state().facts?.category,"Sources by visitors","unit");
 clock.advance(PAUSE_MS);await f.act("breakdowns");
 same(f.state().step,"inventory","return to account");
 same(api.calls.length>n,true,"refresh authorization");
 same(f.state().items?.[0]?.label,"Direct","restore source choice");
 await f.act("filterSites",{filter:"countries"});
 await f.act("selectPeriod",{period:"day"});
 same(f.state().items?.[0]?.marks,["visitors"],"block stale previous country on partial interval");
 await f.act("drill",{},"1");
 const chart=f.state().pieces?.figures as {periods:{series:{before?:unknown}[]}[]};
 same(chart.periods[0]?.series[0]?.before,undefined,"no stale prior series");
 clock.advance(PAUSE_MS);await f.act("breakdowns");await f.act("filterSites",{filter:"all"});
 same(f.state().items?.[0]?.marks?.length??0,0,"no stale site comparison");
 await f.act("selectOverview",{overview:"list"});
 same(f.state().items?.[0]?.off?.includes("drill"),true,"directory has no trend action");
});

test("overview filters never grant access and the period is the only saved report preference",async()=>{
 const clock=fakePorts().clock, saved:string[]=[];
 let visible=false;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"},{id:"two",label:"Second"}],summary:{windows:[{interval:"week",totals:[],measures:[],ranks:{sites:[{label:"one",count:2}]}},{interval:"day",totals:[],measures:[],ranks:{sites:[]}}]}})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock,reports:{period:()=>"day",remember:v=>saved.push(v),visible:()=>visible}});
 await settled();clock.advance(PAUSE_MS);
 await flow.act("selectOverview",{overview:"visitors"});
 same((flow.state().pieces?.figures as {period:string}).period,"day","restored preference");
 await flow.act("selectPeriod",{period:"week"});
 await flow.act("filterSites",{filter:"measured"});
 same(flow.state().items?.map(v=>v.id),["one"],"only observed sites");
 same(saved,["week"],"no site or metric stored");
 const n=api.calls.length;
 clock.advance(900000);await settled();
 await flow.act("traffic",{},"two");
 same(api.calls.length,n,"neither hidden refresh nor forged drill-down");
 visible=true;flow.dispose?.();clock.advance(900000);await settled();
 same(api.calls.length,n,"no refresh after disposal");
});

test("generated history keeps completed days apart from live data and resets on exit",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({
  myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
  deployableInventory:rows({records:[{id:"one",label:"Example"}]}),
  deployableDetails:rows({id:"one"}),
  deployableHealth:rows({id:"one",historyAllowed:true,summary:{windows:[{interval:"week",start:"2025-01-08T00:00:00Z",through:"2025-01-14T23:59:59Z",previousStart:"2025-01-01T00:00:00Z",previousEnd:"2025-01-07T23:59:59Z",totals:[],measures:[]}]}}),
 });
 const f=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 clock.advance(PAUSE_MS);await f.act("inspect",{},"one");
 clock.advance(PAUSE_MS);await f.act("measure");
 clock.advance(PAUSE_MS);await f.act("selectSource",{source:"history"});
 same(api.calls.at(-1)?.includes('metric: "history-requests"'),true,"isolated request history");
 same(f.state().facts?.range?.includes("progress"),false,"closed day");
 same(f.state().facts?.comparison?.includes("01 Jan 2025"),true,"comparison");
 const n=api.calls.length;clock.advance(1000000);await settled();
 same(api.calls.length,n,"archive does not poll");
 await f.act("audience");
 same(api.calls.at(-1)?.includes('metric: "history-visitors"'),true,"visitor estimates");
 same(f.state().off?.includes("field.dimension"),true,"no fictitious drilldown");
 clock.advance(PAUSE_MS);await f.act("record");
 clock.advance(PAUSE_MS);await f.act("measure");
 same(api.calls.at(-1)?.includes('metric: "requests"'),true,"history did not leak");
});

test("progress follows only an active build and stops when the build finishes",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"web",label:"Site"}]}),deployableDetails:rows({id:"web",sections:["history"]}),deployableSection:rows({id:"web",section:"history",revision:"one",records:[{id:"run",label:"Build",note:"Building"}]})});
 const f=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 let active=true;
 const call=api.call.bind(api);
 api.call=async(op,args)=>op==="deployableSection"&&args?.selection==="run"?rows({id:"web",section:"history",revision:"two",watch:active,facts:[{id:"1",label:"Status",note:active?"Building":"Succeeded"}]}):call(op,args);
 await settled();
 for (const [action,id] of [["inspect","web"],["explore","history"],["choose","run"]] as const){
 clock.advance(PAUSE_MS);await f.act(action,{},id);
 }
 same(f.state().items?.[0]?.note,"Building","initial");
 const n=api.calls.length;
 active=false;
 clock.advance(15000);await settled();
 same(f.state().items?.[0]?.note,"Succeeded","refreshed");
 same(api.calls.length,n+1,"rechecked account");
 clock.advance(60000);await settled();
 same(api.calls.length,n+1,"terminal");
});

test("a restricted website opens visitor measures and cannot select request or archive data",async()=>{
 const clock=fakePorts().clock
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"one",label:"Site"}]}),deployableDetails:rows({id:"one",healthAllowed:false}),deployableHealth:rows({id:"one",healthAllowed:false,historyAllowed:false})})
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock})
 await settled();clock.advance(PAUSE_MS);await flow.act("inspect",{},"one");clock.advance(PAUSE_MS);await flow.act("measure")
 same(flow.state().step,"audience","client statistics")
 same(flow.state().off?.includes("health"),true,"no health control")
 same(flow.state().off?.includes("field.source"),true,"no owner archive")
 const calls=api.calls.length
 for(const [a,args] of [["health",{}],["selectSource",{source:"history"}],["selectMetric",{metric:"requests"}]] as const){
 clock.advance(PAUSE_MS);await flow.act(a,args)
 }
 same(api.calls.length,calls,"ignore forged selections")
})

test("review a grouped sandbox edit with explicit removal before a single write",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),deployableInventory:rows({records:[{id:"web",label:"Site"}]}),deployableDetails:rows({id:"web",sections:["settings"]}),deployableSection:rows({id:"web",section:"settings",revision:"one",records:[{id:"configureTest",label:"Edit sandbox",note:"Sandbox only"}]}),deployableChange:rows({id:"web",applied:"configureTest"})});
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 const writes:unknown[]=[];
 const call=api.call.bind(api);
 api.call=async(op,args)=>{if(op==="deployableChange")writes.push(args);return call(op,args)};
 const act=async(op:string,values:Record<string,string>={},item?:string)=>{clock.advance(PAUSE_MS);await flow.act(op,values,item)};
 await settled();await act("inspect",{},"web");await act("explore",{},"settings");await act("choose",{},"configureTest");
 await act("prepare",{field:"tone",entry:"warm"});
 await act("another");
 same(flow.state().step,"edit","add another");
 await act("prepare",{field:"tone",entry:"cold"});
 same(flow.state().step,"edit","reject duplicate");
 await act("settingMode",{mode:"remove",field:"old"});
 same(flow.state().heldFields,["entry"],"value excluded");
 await act("prepare",{field:"old",mode:"remove"});
 same(flow.state().step,"review","review removal");
 same(flow.state().facts?.input,"tone = warm · Remove old","every change visible");
 same(writes.length,0,"no early write");
 await act("apply",{entry:"override"});
 same(writes,[{accountId:"self",siteId:"web",section:"settings",operation:"configureTest",revision:"one",edits:JSON.stringify([{field:"tone",entry:"warm"},{field:"old",remove:true}])}],"one reviewed sandbox operation");
});

import { reportFacts, reportFigures } from "../src/flow/statistics";

test("an incomplete comparison explains both observed periods without inventing a baseline",()=>{
 const sampling={unit:"hour",observed:19,possible:24,previous:3,priorPossible:24};
 const w={interval:"day",start:"2026-12-18T15:00:00Z",through:"2026-12-19T14:45:00Z",sampling};
 const facts=(s:typeof sampling,archive=false)=>reportFacts([{...w,sampling:s}],"day",archive).comparison;
 same(facts(sampling),"Hours with measurements · 19 of 24 this period, 3 of 24 last period. Comparison needs both periods complete.","coverage");
 for(const invalid of [{...sampling,observed:25},{...sampling,unit:"other"},{...sampling,previous:-1},{...sampling,possible:0}])
   same(facts(invalid),"Waiting for observations across both periods.","ignore malformed evidence");
 same(facts(sampling,true),"Two complete periods are unavailable for this measure.","fixed history stays separate");
});
import { number as display } from "../src/pieces/format";

test("report definitions keep exact minor units, local dates and comparable windows",()=>{
  same(display(123456,"currency:USD:2",true),"USD 1,234.56","exact amount");
  same(display(-120,"currency:KWD:3",true),"−KWD 0.120","refund");
  same(display(9876,"currency:JPY:0",true),"JPY 9,876","zero decimals");
  same(display(null,"currency:USD:2"),"—","missing");
  same(display(0,"currency:USD:2"),"USD 0.00","recorded zero");
  same(display(1.1,"currency:USD:2"),"—","fraction of minor unit");
  const w={ interval:"week",start:"2026-04-04T06:00:00Z",through:"2026-04-05T01:00:00Z",
    previousStart:"2026-03-28T06:00:00Z",previousEnd:"2026-03-29T01:00:00Z", comparable:false,
    measures:[{id:"count",points:[]},{id:"value",points:[{at:"4",value:99}],before:[{at:"28",value:1}]}],
    totals:[{id:"count",value:0},{id:"value",value:99,before:1}]};
  const f=reportFacts([w],"week",false,"America/Denver","value");
  same(f.range?.includes("04 Apr 2026 at 19:00"),true,"local time");
  same(f.range?.includes("1 of 1"),true,"selected measure coverage");
  same(f.comparison?.includes("Mar"),false,"incomplete dates hidden");
  same(reportFacts([w],"week",false,"bad/time").range,undefined,"no invented zone");
  const p=reportFigures({windows:[w]},"week","value")!.periods[0]!;
  same(p.counters[0].id,"value","hero");
  same(p.series[0].before,undefined,"hidden chart");
  same(p.counters[0].before,undefined,"hidden prior");
  same(w.totals[1]!.before,1,"immutable");
});

test("generated store reports reauthorize, expose prior measures, select local periods and clear after revocation",async()=>{
  const clock=fakePorts().clock;
  let allowed=true;
  const api=fakeApi({
    myAccounts: rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
    deployableInventory:rows({records:[{id:"shop",label:"Example"}]}),
    deployableDetails:rows({id:"shop",hostname:"shop.example",reportPlacements:["production","sandbox"]}),
    commerceStatistics:args=>allowed ? rows({id:"shop",domain:"demo.example",development:true,placement:args.placement,
      shared:false,zone:"America/Denver",currency:"USD",state:"ready",coverage:"Store-wide",updated:"2026-04-05T01:00:00Z",
      summary:{windows:[{interval:args.period,start:"2026-03-30T06:00:00Z",through:"2026-04-05T01:00:00Z",
        comparable:args.period!=="month",previousStart:"2026-03-23T06:00:00Z",previousEnd:"2026-03-29T01:00:00Z",
        totals:[{id:"total",label:"Total",unit:"currency:USD:2",value:3434,before:1414}],
        measures:[{id:"total",label:"Total",unit:"currency:USD:2",points:[{at:"Now",value:3434}],before:[{at:"Then",value:1414}]}],
        ranks:{products:[{label:"Item",value:3434,unit:"currency:USD:2"}],volume:[{label:"Item",value:3,unit:""}]}}]}})
      : {kind:"refused",code:"DENIED",reference:""},
  });
  const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
  await settled();
  clock.advance(PAUSE_MS);await flow.act("inspect",{},"shop");
  clock.advance(PAUSE_MS);await flow.act("report");
  same(flow.state().step,"report","generated report");
  same(flow.state().facts?.store?.includes("Development"),true,"test label");
  same(flow.state().facts?.comparison?.includes("America/Denver"),true,"store clock");
  same(flow.state().items?.[0]?.note,"USD 34.34","ranking");
  same(JSON.stringify(flow.state().pieces).includes("1414"),true,"prior");
  clock.advance(PAUSE_MS);await flow.act("reportRank",{rank:"volume"});
  same(flow.state().items?.[0]?.note,"3","units");
  clock.advance(PAUSE_MS);await flow.act("reportPeriod",{interval:"month"});
  same(api.calls.at(-1)?.includes("month"),true,"new period");
  same(flow.state().facts?.comparison,"Available history does not cover both periods.","coverage limit");
  same(JSON.stringify(flow.state().pieces).includes("1414"),false,"remove unsupported comparisons");
  clock.advance(PAUSE_MS);await flow.act("reportPlacement",{placement:"sandbox"});
  same(api.calls.at(-1)?.includes("sandbox"),true,"new destination");
  allowed=false;clock.advance(PAUSE_MS);await flow.act("reload");
  same(flow.state().step,"problem","revoked");
  same(flow.state().pieces,{},"no figures");same(flow.state().items,[],"no products");
});

test("Generated sales details retain scope and revoke access to both views",async()=>{
 const clock=fakePorts().clock;
 let allowed=true;
 const key="a".repeat(32);
 const api=fakeApi({
  myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
  deployableInventory:rows({records:[{id:"shop",label:"Shop"}]}),
  deployableDetails:rows({id:"shop",hostname:"shop",reportPlacements:["production"]}),
  commerceStatistics:args=>allowed?rows({id:"shop",domain:"demo.example",development:true,placement:args.placement,
    shared:true,zone:"America/Denver",currency:"USD",state:"ready",coverage:"Measured",updated:"2026-04-05T01:00:00Z",
    summary:{windows:[{interval:args.period,start:"2026-03-30T06:00:00Z",through:"2026-04-05T01:00:00Z",complete:true,comparable:false,
    totals:[],measures:[{id:args.product?"net":"total",label:"Net sales",unit:"currency:USD:2",points:[{at:"Now",value:1200}]}],
    ...(args.product?{product:"Mug"}:{buyers:{new:2,returning:1,unassigned:3},buyerSince:"2026-02-05T00:00:00Z",
    ranks:{products:[{key,label:"Mug",value:1200,unit:"currency:USD:2"}]}})}]}})
    :{kind:"refused",code:"DENIED",reference:""},
 });
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 const act=async(name:string,item?:string)=>{clock.advance(PAUSE_MS);await flow.act(name,{},item)};
 await act("inspect","shop");await act("report");
 await act("reportbuyers");same(flow.state().step,"reportbuyers","generated buyer view");
 same(flow.state().facts?.newbuyers,"2","distinct new buyers");
 same(flow.state().facts?.guestorders,"3","unassigned orders");
 await act("reportback");
 const before=api.calls.length;
 await act("reportdetail","forged");same(api.calls.length,before,"only issued selection");
 await act("reportdetail",flow.state().items?.[0]?.id);
 same(flow.state().step,"reportdetail","generated product view");
 same(api.calls.at(-1)?.includes(key),true,"validated key");
 same(flow.state().facts?.selection,"Mug","selection");
 same(flow.state().facts?.newbuyers,undefined,"no store counts in product");
 await act("reportback");same(flow.state().step,"report","return to store");
 await act("reportdetail",flow.state().items?.[0]?.id);allowed=false;await act("reload");
 same(flow.state().step,"problem","revocation");
 same(flow.state().pieces,{},"cleared trend");same(flow.state().facts,{},"cleared details");
});

test("Store selection reviews an authorized domain and rejects typed or stale IDs",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({
  myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
  deployableInventory:rows({records:[{id:"one",label:"Site"}]}),
  deployableDetails:rows({id:"one",sections:["stores"]}),
  deployableSection:rows({id:"one",revision:"current",section:"stores",records:[{id:"bindTest",label:"Change sandbox store",note:"Sandbox only"}],choices:[{id:"one",label:"first.example"},{id:"two",label:"second.example"}]}),
  deployableChange:rows({id:"one",applied:"bindTest"}),
 });
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 const act=async(name:string,item?:string,values:Record<string,string>={})=>{clock.advance(PAUSE_MS);await flow.act(name,values,item)};
 await act("inspect","one");await act("explore","stores");await act("choose","bindTest");
 same(flow.state().options?.entry?.[1]?.label,"second.example","show authorized labels");
 await act("prepare",undefined,{entry:"foreign"});same(flow.state().step,"value","reject arbitrary reference");
 await act("prepare",undefined,{entry:"two"});
 same(flow.state().step,"review","review first");
 same(flow.state().facts?.input,"second.example","human-readable confirmation");
 same(api.calls.some(x=>x.includes("deployableChange")),false,"uncommitted choice");
 await act("apply");
 same(api.calls.filter(x=>x.includes("deployableChange")&&x.includes("two")&&x.includes("bindTest")).length,1,"apply one reviewed sandbox change");
 same(flow.state().options?.entry,undefined,"clear choices");
});

test("A package review lists all private destinations and only confirms the reviewed run",async()=>{
 const clock=fakePorts().clock;
 const note="Stage revision e on docs.example and help.example. Production stays unchanged.";
 const api=fakeApi({
   myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
   deployableInventory:rows({records:[{id:"docs",label:"Docs"}]}),
   deployableDetails:rows({id:"docs",sections:["history"]}),
   deployableSection:rows({id:"docs",section:"history",revision:"list",records:[{id:"run",label:"Build",note:"Ready"}]}),
   deployableChange:rows({id:"docs",applied:"build"}),
 });
 const call=api.call.bind(api);
 api.call=async(op,args)=>op==="deployableSection"&&args?.selection==="run"?rows({id:"docs",section:"history",revision:"fresh",records:[{id:"build",label:"Build and stage all candidates",note}]}):call(op,args);
 const f=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 for(const [action,id] of [["inspect","docs"],["explore","history"],["choose","run"],["choose","build"]] as const){
   clock.advance(PAUSE_MS);await f.act(action,{},id);
 }
 same(f.state().step,"review","requires confirmation");
 same(f.state().facts?.effect,note,"complete scope");
 same(api.calls.some(c=>c.includes("deployableChange")),false,"no changes yet");
 clock.advance(PAUSE_MS);await f.act("apply",{entry:"other"});
 const calls=api.calls.filter(c=>c.includes("deployableChange"));
 same(calls.length,1,"one submission");
 same(["fresh","build","run"].every(v=>calls[0]!.includes(v))&&!calls[0]!.includes("other"),true,"only the issued review");
});

test("a visitor trend rechecks its ranking page and removes the comparison on loss of access", async () => {
  const clock = fakePorts().clock;
  const cursor = "week.99.0123456789abcdef";
  let revoked = false;
  const reads: unknown[] = [];
  const api = fakeApi({
    myAccounts: rows({sessionAccountId: "active", accounts: [{accountId: "active", role: "viewer"}]}),
    deployableInventory: rows({records: [{id: "shop", label: "Shop"}]}),
    deployableHealth: args => {
      reads.push(args);
      if (revoked) return {kind: "refused", code: "PermissionDenied", reference: ""};
      const tail = args.after === cursor;
      return rows({id: "shop", healthAllowed: false, historyAllowed: false, summary: {windows: [{
        interval: "week", totals: [], pageTotal: 101, pageStart: tail ? 99 : 0, nextPages: tail ? "" : cursor,
        measures: [{points: [{at: "Today", value: 4}], before: [{at: "Yesterday", value: 2}]}],
        ranks: {pages: [{label: tail ? "/catalogue" : "/", count: 4, trend: [4], before: [2]}]},
      }]}});
    },
  });
  const flow = generatedFlow(apps[0]!, api, {openHome() {}, signOut() {}}, {clock});
  const act = async (name: string, item?: string) => {
    clock.advance(PAUSE_MS);
    await flow.act(name, {}, item);
  };
  await settled();
  await act("traffic", "shop");
  await act("pagesnext", ":ranks");
  await act("drill", "1");
  same(flow.state().facts?.result, "/catalogue", "selected the second page");
  await act("breakdowns");
  same(flow.state().items?.[0]?.label, "/catalogue", "kept the server-provided page");
  await act("drill", "1");
  revoked = true;
  await act("breakdowns");
  const base = {accountId: "active", siteId: "shop", metric: "visitors"};
  const page = {...base, after: cursor};
  same(reads, [base, page, page, page], "only the active account and offered continuation");
  same(flow.state().step, "problem", "same account, access withdrawn");
  same(flow.state().facts, {}, "no prior facts");
  same(flow.state().pieces, {}, "no prior chart");
  same(flow.state().items, [], "no prior ranking");
});

for (const [operation, label, note] of [
  ["discardAnalysis", "Discard stale analysis", "Discard revision A after checking B. No build or publication."],
  ["cancelAnalysis", "Cancel my pending analysis", "Cancel revision A after checking A. No build or publication."],
] as const) test(`generated ${operation} confirms only the reviewed analysis and never stages`, async () => {
  const clock = fakePorts().clock;
  const api = fakeApi({
    myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
    deployableInventory: rows({ records: [{ id: "web", label: "Site" }] }),
    deployableDetails: rows({ id: "web", sections: ["history"] }),
    deployableSection: rows({ id: "web", section: "history", revision: "list", records: [{ id: "parked", label: "Analysis", note: "Waiting" }] }),
    deployableChange: rows({ id: "web", applied: operation }),
  });
  const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock });
  await settled();
  async function act(action: string, item?: string) {
    clock.advance(PAUSE_MS);
    await flow.act(action, {}, item);
  }
  await act("inspect", "web");
  await act("explore", "history");
  const call = api.call;
  const records: { id: string; label: string; note: string }[] = [{ id: operation, label, note }];
  if (operation === "cancelAnalysis") records.unshift({ id: "build", label: "Build and stage", note: "Replace candidate." });
  api.call = async (name, args) => name === "deployableSection" && args?.selection === "parked"
    ? rows({ id: "web", section: "history", revision: "reviewed", records })
    : call(name, args);
  await act("choose", "parked");
  await act("choose", operation === "discardAnalysis" ? "build" : "discardAnalysis");
  same(flow.state().step, "section", "cannot invent an action");
  await act("choose", operation);
  same(flow.state().step, "review", "requires explicit confirmation");
  same(flow.state().facts?.effect, note, "review describes both revisions");
  await act("cancel");
  same(api.calls.some((x) => x.startsWith("builtin deployableChange(")), false, "leaving review changes nothing");
  await act("choose", operation);
  await act("apply");
  await act("apply");
  same(api.calls.filter((x) => x.startsWith("builtin deployableChange(")), [
    `builtin deployableChange(accountId: "self", siteId: "web", section: "history", selection: "parked", operation: "${operation}", revision: "reviewed")`,
  ], "only the inspected attempt can change");
});

test("generated buyer access shows a staff check, cancels and confirms against the same application",async()=>{
 const clock=fakePorts().clock;
 const note="I verified access in the store. No store access or email changes.";
 let verified=false;
 const api=fakeApi({
  myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
  deployableInventory:rows({records:[{id:"web",label:"Site"}]}),
  deployableDetails:rows({id:"web",sections:["accessPending","accessFailed"]}),
  deployableSection:args=>args.selection==="lead"
   ?rows({id:"web",section:"accessPending",revision:"v2",facts:[{id:"0",label:"Buyer access",note:"Pending verification"}],records:[{id:"grantVerified",label:"Record verified access",note}]})
   :rows({id:"web",section:"accessPending",revision:"v1",records:verified?[]:[{id:"lead",label:"Sample",note:"Check access"}]}),
  deployableChange:()=>{verified=true;return rows({id:"web",applied:"grantVerified"})},
 });
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 async function act(name:string,item?:string){clock.advance(PAUSE_MS);await flow.act(name,{},item)}
 await act("inspect","web");
 same(flow.state().items?.map(x=>x.id),["accessPending","accessFailed"],"authorized queues");
 await act("explore","accessPending");await act("choose","lead");
 await act("choose","removalVerified");
 same(flow.state().step,"section","unoffered change ignored");
 await act("choose","grantVerified");
 same(flow.state().step,"review","requires confirmation");
 same(flow.state().facts?.effect,note,"purpose of the staff check");
 await act("cancel");
 same(api.calls.some(call=>call.includes("deployableChange")),false,"cancel is read-only");
 await act("choose","grantVerified");
 await act("apply");
 same(api.calls.filter(call=>call.includes('section: "accessPending", selection: "lead", operation: "grantVerified", revision: "v2"')).length,1,"one reviewed result");
 same(flow.state().step,"details","confirmed outcome");
 await act("explore","accessPending");
 same(flow.state().items,[],"completed application leaves pending queue");
});

test("a decision reopens the current record with fresh scope and keeps text through review",async()=>{
 const clock=fakePorts().clock;
 const api=fakeApi({
  myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
  deployableInventory:rows({records:[{id:"web",label:"Site"}]}),
  deployableDetails:rows({id:"web",sections:["reviewLog","reviews"]}),
  deployableSection:args=>{
   if(args.section==="reviewLog")return args.selection
    ?rows({id:"web",section:"reviewLog",revision:"audit",related:{id:"7",label:"Current review",note:"Revision 2"}})
    :rows({id:"web",section:"reviewLog",revision:"log",records:[{id:"7",label:"Prior decision",note:"Revision 1"}]});
   return rows({id:"web",section:"reviews",revision:"fresh",subject:"Current words",records:[{id:"declineReview.unrelated",label:"Decline",note:"Off topic"}]});
  },
  deployableChange:rows({id:"web",applied:"declineReview.unrelated"}),
 });
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 async function act(name:string,item?:string){clock.advance(PAUSE_MS);await flow.act(name,{},item)}
 await act("inspect","web");await act("explore","reviewLog");await act("choose","7");
 same(flow.state().items?.[0]?.id,":related","reopen available");
 await act("choose","7");
 same(flow.state().step,"section","no command for the raw target");
 await act("choose",":related");
 same(api.calls.at(-1)?.includes('section: "reviews", selection: "7"'),true,"fresh target read even for same key");
 await act("parent");
 same(flow.state().items?.[0]?.id,":related","back to decision");
 await act("choose",":related");await act("choose",":group.declineReview");
 same(flow.state().items?.[0]?.note,"Current words","words retained with reasons");
 await act("choose","declineReview.unrelated");
 same(flow.state().facts?.subject,"Current words","words retained for confirmation");
 same(flow.state().facts?.effect,"Off topic","reason separate");
 same(api.calls.some(c=>c.includes("deployableChange")),false,"read only so far");
 await act("apply");
 same(api.calls.filter(c=>c.includes('section: "reviews", selection: "7", operation: "declineReview.unrelated", revision: "fresh"')).length,1,"review bound to fresh revision");
 same(api.calls.some(c=>c.includes("Current words")),false,"no review text in request");
});

test("search follows the authorized list and stays out of detail reads and writes",async()=>{
 const clock=fakePorts().clock;
 const cursor="f."+"1".repeat(64)+"."+"z".repeat(128);
 const term='A "Title" %_ café';
 const sent: Record<string,string|number>[]=[];
 let denied=false;
 const api=fakeApi({
  myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
  deployableInventory:rows({records:[{id:"web",label:"Site"}]}),
  deployableDetails:rows({id:"web",sections:["reviewLog","reviews","history"]}),
  deployableSection:a=>{
   sent.push(a);
   if(denied)return {kind:"refused",code:"PermissionDenied",reference:""};
   const base={id:"web",section:a.section,revision:"rev"};
   if(!a.selection)return rows({...base,next:a.searchKey&&!a.after?cursor:"",records:[{id:"7",label:"Decision",note:""}]});
   if(a.section==="reviewLog")return rows({...base,related:{id:"decision.7",label:"Current review",note:""}})
   return rows({...base,records:[{id:"publishReview",label:"Publish",note:"Current text"}]});
  },
  deployableChange:a=>{sent.push(a);return rows({id:"web",applied:"publishReview"})},
 });
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 async function act(name:string,item?:string,search=""){clock.advance(PAUSE_MS);await flow.act(name,{search},item)}
 await act("inspect","web");await act("explore","history");
 same(flow.state().off?.includes("field.search"),true,"hidden elsewhere");
 await act("search",undefined,"other");same(sent.length,1,"unoffered action");
 await act("parent");await act("explore","reviewLog");
 same(flow.state().off?.includes("field.search"),false,"available on queue");
 await act("search",undefined,"x".repeat(81));same(sent.length,2,"overlong");
 await act("search",undefined," "+term+" ");same(sent.at(-1)?.searchKey,term,"trim search");
 await act("older",":pages","unsubmitted");same(sent.at(-1)?.after,cursor,"long continuation");same(sent.at(-1)?.searchKey,term,"applied term");
 await act("choose","7");same(flow.state().values.search,undefined,"no detail input");same(sent.at(-1)?.searchKey,undefined,"no search on decision");
 await act("choose",":related");same(sent.at(-1)?.searchKey,undefined,"no search on review");
 await act("parent");await act("parent");
 same(sent.at(-1)?.after,cursor,"restored anchor");same(flow.state().values.search,term,"return to same query");
 await act("search",undefined,"indigo");same(sent.at(-1)?.after,undefined,"changed search resets paging");
 await act("clear");same(sent.at(-1)?.searchKey,undefined,"unfiltered read");
 await act("search",undefined,term);await act("choose","7");await act("choose",":related");
 await act("choose","publishReview");await act("apply");
 same(sent.at(-1),{accountId:"self",siteId:"web",section:"reviews",selection:"decision.7",operation:"publishReview",revision:"rev"},"exact reviewed action");
 await act("explore","reviews");same(sent.at(-1)?.searchKey,undefined,"new list starts clean");
 await act("search",undefined,term);denied=true;await act("reload");
 same(flow.state().step,"problem","revoked");
 same(flow.state().values.search,undefined,"do not retain search on failure");
});

test("merchant stages preserve the selected page and leave detail and decision calls unchanged", async () => {
 const clock = fakePorts().clock;
 const sent: Record<string,string|number>[] = [];
 let granted = true;
 const api = fakeApi({
  myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
  deployableInventory:rows({records:[{id:"web",label:"Site"}]}),
  deployableDetails:rows({id:"web",sections:["applications","history"]}),
  deployableSection:a=>{
   sent.push(a);
   const base={id:"web",section:a.section,revision:"rev"};
   if(a.selection)return rows({...base,records:[{id:"approve",label:"Approve application",note:"Record decision"}]});
   const stage=granted && a.section==="applications" ? a.stage??"all" : undefined;
   return rows({...base,stage,next:stage==="ready"&&!a.after?"cursor":"",records:[{id:"lead",label:"Application",note:""}]});
  },
  deployableChange:a=>{sent.push(a);return rows({id:"web",applied:"approve"})},
 });
 const flow=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
 await settled();
 async function act(name:string,item?:string,stage=""){clock.advance(PAUSE_MS);await flow.act(name,{stage},item)}
 await act("inspect","web");await act("explore","history");
 same(flow.state().off?.includes("field.stage"),true,"hidden on other lists");
 await act("parent");await act("explore","applications");
 same(flow.state().values.stage,"all","ordinary first read");
 await act("selectStage",undefined,"invented");same(sent.length,2,"unknown stage");
 await act("selectStage",undefined,"ready");same(sent.at(-1)?.stage,"ready","authorized stage");
 same(flow.state().items?.at(-1)?.says?.older,"Newer","oldest first");
 await act("older",":pages");same(sent.at(-1)?.after,"cursor","next page");
 await act("choose","lead");same(sent.at(-1)?.stage,undefined,"detail");
 same(flow.state().off?.includes("field.stage"),true,"no control on detail");
 await act("parent");same(sent.at(-1)?.after,"cursor","restored page");same(sent.at(-1)?.stage,"ready","restored stage");
 await act("selectStage",undefined,"approved");same(sent.at(-1)?.after,undefined,"reset anchor");
 await act("selectStage",undefined,"all");same(sent.at(-1)?.stage,undefined,"no stage on unfiltered read");
 await act("selectStage",undefined,"ready");await act("choose","lead");await act("choose","approve");await act("apply");
 same(sent.at(-1),{accountId:"self",siteId:"web",section:"applications",selection:"lead",operation:"approve",revision:"rev"},"scoped write");
 granted=false;await act("explore","applications");same(flow.state().off?.includes("field.stage"),true,"hidden without grant");
 const calls=sent.length;await act("selectStage",undefined,"ready");same(sent.length,calls,"unoffered stage");
});

test("a visible account trend refreshes its source by label and falls back on ambiguity", async () => {
  const clock = fakePorts().clock;
  let visible = false, reads = 0;
  const rank = (label: string, count: number) => ({ label, count, trend: [count] });
  let leaders = [rank("Direct", 3)];
  const api = fakeApi({
    myAccounts: rows({sessionAccountId:"self", accounts:[{accountId:"self"}]}),
    deployableInventory: () => {
      reads++;
      return rows({records: [], summary:{windows:[{
        interval:"week", totals:[], measures:[{points:[{at:"Today",value:20}]}],
        ranks:{"source-visitors":leaders},
      }]}});
    },
  });
  const f = generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock,
    reports:{period:()=>null,remember(){},visible:()=>visible}});
  await settled();
  clock.advance(PAUSE_MS);
  await f.act("selectOverview",{overview:"visitors"});
  await f.act("filterSites",{filter:"source-visitors"});
  await f.act("drill",{},"1");
  same(f.state().step,"trend","opened");
  const n=reads;
  leaders=[rank("Search",9),rank("Direct",4)];
  clock.advance(900000); await settled();
  same(reads,n,"hidden trend stays idle");
  visible=true;
  clock.advance(900000); await settled();
  same(reads,n+1,"visible trend rechecks the report");
  same(f.state().step,"trend","stay on trend");
  same(f.state().facts?.result,"Direct","keep source across changed ranks");
  const figure=f.state().pieces?.figures as {periods:{counters:{value:number}[]}[]};
  same(figure.periods[0]?.counters[0]?.value,4,"follow new source count");
  leaders=[rank("Direct",10),rank("Direct",4)];
  clock.advance(900000);await settled();
  same(f.state().step,"inventory","ambiguous rows fall back to authorized list");
  same(f.state().facts?.result,undefined,"old selection removed");
  f.dispose?.();
});

test("a visible website trend rechecks the same page and clears on revocation without a click", async () => {
  const clock=fakePorts().clock;
  const cursor="week.99.0123456789abcdef";
  let revoked=false;
  const seen:unknown[]=[];
  const api=fakeApi({
    myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
    deployableInventory:rows({records:[{id:"web",label:"Example"}]}),
    deployableHealth:a=>{
      seen.push(a.after);
      if (revoked) return {kind:"refused",code:"PermissionDenied",reference:""};
      const tail=a.after===cursor;
      return rows({id:"web",healthAllowed:false,summary:{windows:[{
        interval:"week",totals:[],pageTotal:101,pageStart:tail?99:0,nextPages:tail?"":cursor,
        measures:[{points:[{at:"Today",value:4}]}],
        ranks:{pages:[{label:tail?"/second":"/first",count:4,trend:[4]}]},
      }]}});
    },
  });
  const f=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock});
  await settled();
  for (const [action,item] of [["traffic","web"],["pagesnext",":ranks"],["drill","1"]] as const) {
    clock.advance(PAUSE_MS); await f.act(action,{},item);
  }
  same(f.state().facts?.result,"/second","opened page two");
  clock.advance(900000);await settled();
  same(seen,[undefined,cursor,cursor],"preserve the authorized page cursor");
  same(f.state().step,"trend","retain the authorized chart");
  revoked=true;
  clock.advance(900000);await settled();
  same(f.state().step,"problem","automatic refusal");
  same(f.state().facts,{},"clear selected label");
  same(f.state().pieces,{},"clear selected chart");
  const n=seen.length;
  clock.advance(900000);await settled();
  same(seen.length,n,"no retries on denial");
});

test("an overdue report rechecks immediately on return and drops its pending listener when closed", async () => {
  const clock = fakePorts().clock;
  let visible = false;
  const waiting = new Set<()=>void>();
  const reports = {
    period:()=>"day", remember(){}, visible:()=>visible,
    whenVisible(wake:()=>void) {waiting.add(wake);return ()=>{waiting.delete(wake)}},
  };
  const api=fakeApi({
    myAccounts:rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}),
    deployableInventory:rows({records:[],summary:{windows:[{interval:"day",totals:[],measures:[]}]}}),
  });
  const f=generatedFlow(apps[0]!,api,{openHome(){},signOut(){}},{clock,reports});
  await settled();clock.advance(PAUSE_MS);
  await f.act("selectOverview",{overview:"visitors"});
  const n=api.calls.length;
  clock.advance(300000);await settled();
  same(api.calls.length,n,"no background reads");
  same(waiting.size,1,"wait only once for visibility");
  visible=true;
  for(const wake of [...waiting])wake();
  await settled();
  same(api.calls.length,n+2,"scope and report on return");
  same(waiting.size,0,"listener released");
  visible=false;clock.advance(300000);await settled();
  same(waiting.size,1,"second cycle");
  f.dispose?.();
  same(waiting.size,0,"closing cancels the pending read");
});

// Each case is one independent offer. Mutually exclusive transitions are
// never presented together. Live tests supply the actual provider policies.
const sectionActions: Record<string, string[]> = {
  placements: [],
  sourceConnection: ["checkConnection","setConnection.1"],
  siteAccess: ["issueAccess","rotateAccess","issueGuest","revokeAccess","accessExpiry"],
  reviewWork: ["publishReview","removeReview.profanity","declineReview.unrelated","askToFix.unrelated","escalate","resolveFollowup"],
  wholesaleWork: ["approve","reject","revoke","grantVerified","grantFailed","grantRetry","removalVerified","removalFailed","removalRetry","recordTerms","recordFollowUp","followUpFailed"],
  release: ["pause", "resume", "promote","recoverSandbox"],
  history: ["build", "restore", "recoverBuild", "discardAnalysis", "cancelAnalysis"],
  source: ["automation", "analyze"],
  tracking: [
    "checkSource", "archiveSource", "restoreSource", "runPipeline", "rerunPipeline",
    "rerunFailedPipeline", "cancelPipeline", "notifyRead", "notifyAll", "notifyOff",
    "notifyIssues", "notifyEmail", "notifyStopEmail", "notifyDiscord", "notifyStopDiscord",
  ],
  buildSettings: [],
  domains: ["addDomain", "remove.sample"],
  stores: ["bind", "bindTest"],
  waitingReviews: ["resolveFollowup", "publishReview", "declineReview.unrelated", "askToFix.profanity", "escalate"],
  publishedReviews: ["resolveFollowup", "removeReview.reviewer_request", "escalate"],
  reviews: ["resolveFollowup", "publishReview", "declineReview.unrelated", "askToFix.profanity", "removeReview.profanity", "escalate"],
  reviewLog: [],
  reviewSettings: ["hideReviews"],
  reviewFollowup: ["publishReview", "declineReview.unrelated", "askToFix.profanity", "removeReview.profanity", "escalate", "resolveFollowup"],
  declinedReviews: ["publishReview","escalate","resolveFollowup"],
  removedReviews: ["publishReview","escalate","resolveFollowup"],
  applications: ["recordTerms", "recordFollowUp", "followUpFailed", "approve", "reject", "revoke", "grantVerified", "grantFailed", "grantRetry", "removalVerified", "removalFailed", "removalRetry"],
  accessPending: ["recordFollowUp", "followUpFailed", "grantVerified", "grantFailed", "removalVerified", "removalFailed"],
  accessFailed: ["recordFollowUp", "followUpFailed", "grantRetry", "removalRetry"],
  wholesale: ["open", "close", "publishTerms", "publishMapPolicy", "publishPriceSheet", "requireTerms", "waiveTerms", "enableFollowUp", "disableFollowUp"],
  settings: ["open", "close", "configure", "configureTest"],
};

test("MI5 every generated section and step has a reviewed route", () => {
  same(apps[0]!.sections.map(s => s.id).sort(), Object.keys(sectionActions).sort(), "audit new sections");
  same(GENERATED_STEPS, ["loading", "inventory", "repository", "details", "section", "edit", "form", "value",
    "review", "statistics", "audience", "report", "reportdetail", "reportbuyers", "trend", "problem"], "audit new steps");
});
for (const spec of apps[0]!.sections) {
  const section = spec.id;
  for (const operation of sectionActions[section]?.length ? sectionActions[section]! : [""]) {
    test("MI5 website " + section + " " + (operation || "read only"), async () => {
      const clock = fakePorts().clock;
      const api = fakeApi({
        myAccounts: rows({ sessionAccountId: "self", accounts: [{ accountId: "self" }] }),
        deployableInventory: rows({ records: [{ id: "web", label: "Site" }] }),
        deployableDetails: rows({ id: "web", sections: [section] }),
        deployableSection: args => rows({
          id: "web", section, revision: args.selection ? "detail" : "page",
          records: spec.detail && !args.selection ? [{ id: "row", label: "Record", note: "Inspect" }]
            : operation ? [{ id: operation, label: "Action", note: "Review effect" }] : [],
          choices: section === "stores" ? [{ id: "chosen", label: "Authorized" }] : [],
        }),
        deployableChange: rows({ id: "web", applied: operation }),
      });
      const pilot = new Pilot();
      pilot.enable();
      const flow = generatedFlow(apps[0]!, api, { openHome() {}, signOut() {} }, { clock,pilot });
      const act = async (name: string, item?: string, values: Record<string, string> = {}) => {
        clock.advance(PAUSE_MS);
        await flow.act(name, values, item);
      };
      const writes = () => api.calls.filter(q => q.startsWith("builtin deployableChange("));
      await settled();
      await act("inspect", "web");
      await act("explore", "not-offered");
      same(flow.state().step, "details", "reject an invented section");
      await act("explore", section);
      if(section===apps[0]!.placement.section){
        // A website cannot offer an account placement, even with an invented section.
        // The real account path is exercised by placement.test.ts.
        same(flow.state().step,"details","no placement through a website");
        same(api.calls.some(c=>c.includes("deployablePlacement")||c.includes("deployableChange")),false,"no placement dispatch");
        same(pilot.summary(),[],"placement excluded");pilot.disable();
        flow.dispose?.();
        return;
      }
      if (spec.detail) await act("choose", "row");
      await act("choose", "not-offered");
      same(flow.state().step, "section", "reject an invented operation");
      if (operation) {
        const group = spec.groups?.find(g => operation.startsWith(g.id + "."));
        if (group) await act("choose", ":group." + group.id);
        await act("choose", operation);
        const editor = apps[0]!.editors.find(e => e.id === operation);
        const form = apps[0]!.forms.find(f => f.operations.includes(operation));
        if (form) {
          same(flow.state().step, "form", "declared inputs");
          const values:Record<string,string> = {version:"Policy 1","pass-minutes":"90","pass-subject":"",body:"Sample terms",reference:"case-1",entry:"web.example.test"};
          await act("prepare", undefined, Object.fromEntries(form.fields.map(f => [f.id,values[f.id]!])));
        } else if (editor) {
          same(flow.state().step, editor.pair ? "edit" : "value", "typed editor");
          await act("prepare", undefined, editor.pair ? {field:"theme", entry:"blue"} : {entry:"chosen"});
        }
        same(flow.state().step, "review", "review before change");
        same(writes().length, 0, "no earlier write");
        await act("apply");
        const issued=section==="siteAccess"&&["issueAccess","rotateAccess"].includes(operation);
        same(flow.state().step, issued?"section":"details", "return to website or show one-time result");
        if(issued)same(flow.state().items?.[0]?.id,"fact.code","private receipt");
        const changes = writes();
        same(changes.length, 1, "one change");
        const request = changes[0]!;
        for (const [name, value] of Object.entries({
          accountId:"self", siteId:"web", section, operation, revision: spec.detail ? "detail" : "page",
        })) same(request.includes(name + ': "' + value + '"'), true, "bound " + name);
        same(request.includes('selection: "row"'), !!spec.detail, "bind only the selected record");
      } else {
        await act("apply");
        same(writes().length, 0, "read only");
      }
      if((section==="settings"||section==="release")&&operation&&operation!=="recoverSandbox"){
        same(pilot.summary()[0]?.value.includes("Completed 1"),true,"checked result counted");
      }else same(pilot.summary(),[],"private or unreviewed tasks are excluded");
      pilot.disable();
      flow.dispose?.();
    });
  }
}

test("MI5 a stale route cannot dispatch a different inventory operation", async () => {
  for (const key of ["path","screen","inventory"]) {
    const api = fakeApi({});
    let exited = false;
    const flow = generatedFlow({ ...apps[0]!, [key]: "other" }, api, {
      openHome() { exited = true; }, signOut() {},
    }, { clock: fakePorts().clock });
    await settled();
    same(flow.state().step, "problem", key);
    await flow.act("home");
    same(exited, true, "back to the directory");
    same(api.calls, [], "no account or record call");
  }
});

test("MI6 ranked trends keep exact counts and localize the current and previous series", async () => {
  const clock = fakePorts().clock;
  const source = {label: "Direct", count: 12345, trend: [12345], before: [12000]};
  const points = [{at: "2026-02-08T00:00:00Z", value: 12345}];
  const before = [{at: "2026-02-01T00:00:00Z", value: 12000}];
  const week = {
    interval: "week", comparable: true, totals: [{id: "views", value: 12345}],
    measures: [{id: "views", label: "Page views", points, before}],
    ranks: {"source-visitors": [source]},
  };
  const api = fakeApi({
    myAccounts: rows({sessionAccountId: "self", accounts: [{accountId: "self"}]}),
    deployableInventory: rows({records: [{id: "1", label: "Website"}], summary: {windows: [week]}}),
  });
  const format = {language: "de-DE", timezone: "America/Denver"};
  const reports = {format, visible: () => true, period: () => null, remember() {}};
  const f = generatedFlow(apps[0]!, api, {openHome() {}, signOut() {}}, {clock, reports});
  await settled();
  clock.advance(PAUSE_MS);
  await f.act("selectOverview", {overview: "views"});
  await f.act("filterSites", {filter: "source-visitors"});
  same(f.state().items?.[0]?.note, "12.345", "localized rank");
  const chart = () => f.state().pieces?.figures as {
    language: string;
    periods: {counters: {value: number}[]; series: {points: {at: string}[]; before: {at: string}[]}[]}[];
  };
  const overview = chart().periods[0]!.series[0]!;
  await f.act("drill", {}, "1");
  same(f.state().step, "trend", "drill into the rank");
  const current = chart().periods[0]!;
  same(current.counters[0]?.value, 12345, "never parse a localized label as the value");
  same(chart().language, "de-DE", "trend keeps locale");
  for (const series of [overview, current.series[0]!]) {
    for (const point of [series.points[0]!, series.before[0]!]) {
      same(point.at.includes("17:00"), true, "display time on both sides of comparison");
    }
  }
  same(points[0]!.at, "2026-02-08T00:00:00Z", "original observations intact");
  f.dispose?.();
});
