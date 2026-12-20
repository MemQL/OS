import { ok, same, test } from "./harness";
import { fakeApi, fakePorts, later, rows, settled } from "./fakes";
import { generatedRuntime } from "../src/flow/load-generated";
import { generatedFlow } from "../src/flow/generated";
import { PAUSE_MS } from "../src/flow/gate";
import { render } from "../src/http/api";
import { show } from "../src/flow/flow";
import { plain } from "../src/draw/plain/plain";
import { stage, unstage, viewOf } from "./fixtures";
import apps from "../src/builtin/apps.json";

const repo = "https://github.com/example/test-site";
const revision = "c".repeat(64);
const publicChoice = {id:"",label:"Public repository"};
const saved = {id:"source_1",label:"GitHub connection 1"};
const inputs = {package:"first",url:repo,branch:"release/v2",connection:saved.id};

async function registration() {
  const clock=fakePorts().clock;
  const env = { account:"self", member:true, allow:true, choices:[saved], recent:undefined as unknown, review:{}, success:true };
  const calls:Record<string, string | number>[]=[];
  const api=fakeApi({
    myAccounts:()=>rows({sessionAccountId:env.account, accounts:env.member?[{accountId:env.account}]:[]}),
    deployableInventory:()=>rows({records:[],canRegister:env.allow}),
    deployableSource:args=>{
      calls.push(args);
      const {packageId,repoUrl,repoRef,connection}=args;
      if (!packageId) return rows({connections:env.choices,recent:env.recent});
      if (args.revision) return env.success ? rows({packageId,status:"active"}) : {kind:"unreachable"};
      return rows({packageId,repoUrl,repoRef:repoRef??"",connectionLabel:connection?saved.label:publicChoice.label,revision,...env.review});
    },
  });
  const flow=generatedFlow(generatedRuntime,apps[0]!,api,{openHome(){},signOut(){}},{clock});
  await settled();
  async function act(name:string, values:Record<string,string>={}) {
    clock.advance(PAUSE_MS);
    await flow.act(name,values);
  }
  return {env,api,act,flow,calls,clock};
}

test("empty inventory offers public registration and commits the exact reviewed request once",async()=>{
  const {flow,api,act,calls,env}=await registration();
  env.choices=[];
  same(flow.state().step,"inventory","empty list");
  ok(!flow.state().off?.includes("register"),"permitted action");
  await act("register");
  same(flow.state().options,{connection:[publicChoice]},"no personal connection required");
  await act("prepare",{package:"site",url:repo,revision:"forged",token:"ignored"});
  same(flow.state().step,"review","read-only review");
  ok(flow.state().facts?.repository?.includes("Default branch"),"default explained");
  same(flow.state().facts?.connection,publicChoice.label,"public reviewed");
  const payload={accountId:"self",packageId:"site",repoUrl:repo};
  same(calls,[{accountId:"self"},payload],"no write before confirmation");
  await act("apply",{package:"other",url:"https://github.com/example/wrong"});
  await act("apply");
  same(calls[2],{...payload,revision},"reviewed only");
  same(calls.length,3,"exactly once");
  same(flow.state().step,"inventory","returns to directory");
  same(flow.state().notice?.id,"registered","success acknowledged");
  same(api.calls.filter(x=>x==="builtin myAccounts()").length,4,"fresh account before each step");
});

test("generated registration uses an offered connection and rechecks on edit and cancel",async()=>{
  const {flow,act,calls}=await registration();
  await act("register");
  same(flow.state().options?.connection,[publicChoice,saved],"only offered choices");
  await act("prepare",inputs);
  same(flow.state().facts?.connection,saved.label,"connection label");
  ok(!JSON.stringify(flow.state()).includes(saved.id),"connection key hidden in review");
  await act("revise");
  same(flow.state().step,"repository","return to form");
  same(flow.state().values,inputs,"keep the reviewed draft");
  await act("prepare",inputs);
  await act("cancel");
  await act("apply");
  same(flow.state().step,"inventory","cancelled");
  ok(!calls.some(x=>x.revision),"no accidental write");
  await act("register");
  await act("prepare",inputs);
  await act("apply");
  same(calls.at(-1),{accountId:"self",packageId:"first",repoUrl:repo,repoRef:"release/v2",connection:saved.id,revision},"private confirmation");
});

test("registration refuses invented choices, invalid references and URLs before API calls",async()=>{
  const {flow,api,act}=await registration();
  await act("register");
  const before=api.calls.length;
  for (const bad of [
    {connection:"other"},{package:""},{package:"bad.id"},{package:"x".repeat(65)},
    ...["../a","main..old","hidden/.file","a.lock/v1","v.LOCK","end.","end/","a//b","a b","a".repeat(101)].map(branch=>({branch})),
    ...["https://other.example/a/b","https://person@github.com/a/b","https://github.com/a--b/r","https://github.com/example/..",repo+"?key=x",repo+"#private",repo+"/",repo+".GiT",repo+"/path"].map(url=>({url})),
  ]) {
    await act("prepare",{...inputs,...bad});
    same(flow.state().step,"repository","stay on form");
    same(api.calls.length,before,"no request");
  }
});

test("API permits the full canonical GitHub path only on the repository operation",()=>{
  const repoUrl="https://github.com/"+"a".repeat(39)+"/"+"b".repeat(100);
  ok(render("builtin","deployableSource",{repoUrl}).includes(repoUrl),"full URL");
  for(const [operation,url] of [["anotherOperation",repoUrl],["deployableSource",repo+".git"],["deployableSource","https://other.example/a/b"]] as const) {
    let accepted=false;
    try {render("builtin",operation,{repoUrl:url}); accepted=true;}catch{/* expected */}
    ok(!accepted,"narrow URL rule");
  }
});

test("registration requires an inventory offer and fails closed when the account changes",async()=>{
  const {env,flow,act,calls}=await registration();
  env.allow=false;
  await act("reload");
  ok(flow.state().off?.includes("register"),"registration hidden");
  await act("register");
  same(calls,[],"cannot bypass a hidden action");
  for (const stage of ["register","prepare","apply"]) {
    const s=await registration();
    if(stage!=="register") await s.act("register");
    if(stage==="apply") await s.act("prepare",inputs);
    const n=s.calls.length;
    s.env.account="other";
    await s.act(stage,inputs);
    same(s.calls.length,n,"no cross-account requests");
    same(s.flow.state().step,"problem","switch rejected");
    same(s.flow.state().facts,{},"cleared facts");
    same(s.flow.state().values,{},"cleared inputs");
    same(s.flow.state().options,{},"cleared connections");
    await s.act("load");
    await s.act("apply");
    same(s.calls.length,n,"no stale write");
  }
});

test("registration refuses mismatched review fields and ambiguous connection lists",async()=>{
  for(const review of [{packageId:"different"},{repoRef:"other"},{repoUrl:"https://github.com/example/other"},{connectionLabel:"other"},{revision:"abcd"},{revision:"A".repeat(64)}]){
    const {flow,act,env,calls}=await registration();
    env.review=review;
    await act("register");
    await act("prepare",inputs);
    await act("apply");
    same(flow.state().step,"problem","mismatch refused");
    ok(!calls.some(x=>x.revision),"no write");
  }
  for (const choices of [[saved,saved],[{...saved,label:publicChoice.label}],[{...saved,id:"x.y"}],[{...saved,label:"secret/path"}],Array.from({length:51},(_,i)=>({id:"c"+i,label:"choice "+i}))]){
    const {flow,act,env}=await registration();
    env.choices=choices;
    await act("register");
    same(flow.state().step,"problem","bad list refused");
  }
});

test("registration never retries a write after a lost response",async()=>{
  const {flow,act,env,calls}=await registration();
  env.success=false;
  await act("register");
  await act("prepare",inputs);
  await act("apply");
  same(flow.state().step,"problem","ambiguous result");
  await act("load");
  await act("apply");
  same(calls.filter(x=>x.revision).length,1,"never replay");
});

test("registration rechecks membership and discards an unavailable connection", async()=>{
  const {env,flow,act,calls}=await registration();
  await act("register");
  await act("prepare",inputs);
  env.choices=[];
  await act("revise");
  same(flow.state().step,"problem","no silent change to public");
  await act("load");
  await act("register");
  await act("prepare",{package:"demo",url:repo});
  env.member=false;
  await act("apply");
  same(flow.state().step,"problem","membership disappeared");
  ok(!calls.some(x=>x.revision),"no write");
});

test("generated registration click-through keeps the public default in radios and lists",async()=>{
  for(const n of [0,12]){
    const {clock,flow,env,calls}=await registration();
    env.choices=Array.from({length:n},(_,i)=>({id:"choice"+i,label:"Connection "+i}));
    const host=stage(n?1024:320);
    const drawing=show(plain,host,viewOf("deployables/sites",0,"quiet","neutral"),flow);
    const click=async(id:string)=>{
      clock.advance(PAUSE_MS);
      const button=host.querySelector<HTMLButtonElement>('[data-action="'+id+'"]');
      ok(button,"missing button "+id);
      button.click();
      await settled();
    };
    try{
      await click("register");
      same(host.querySelector<HTMLInputElement|HTMLSelectElement>("input:checked,select")?.value,"","public selected");
      host.querySelector<HTMLInputElement>("#package")!.value="demo";
      host.querySelector<HTMLInputElement>("#url")!.value=repo;
      await click("prepare");
      same(flow.state().step,"review","explicit confirmation");
      ok(host.textContent?.includes("Default branch") && host.textContent.includes("automatic builds off"),"explain effects");
      ok(!calls.some(c=>c.revision),"no write");
      await click("apply");
      same(calls.at(-1),{accountId:"self",packageId:"demo",repoUrl:repo,revision},"public connection omitted");
      ok(host.textContent?.includes("Repository registered"),"confirmation");
    }finally{drawing.destroy();unstage();}
  }
});


test("leaving during the account check prevents registration from an obsolete review",async()=>{
  const {flow,api,act,calls}=await registration();
  await act("register");
  await act("prepare",inputs);
  const waiting=later<ReturnType<typeof rows>>();
  const original=api.call;
  api.call=(name,args)=>name==="myAccounts"?waiting.call():original(name,args);
  const confirmation=act("apply");
  flow.dispose?.();
  waiting.answer(rows({sessionAccountId:"self",accounts:[{accountId:"self"}]}));
  await confirmation;
  ok(!calls.some(c=>c.revision),"left before the write");
});

test("the repository form lists recent sources separately from websites and hides extra data",async()=>{
  const {act,flow,env}=await registration();
  env.recent=[{id:"docs",automatic:false,credentialId:"hidden"},{id:"blog",automatic:true}];
  await act("register");
  same(flow.state().items?.map(x=>[x.label,x.note]),[["docs","Automatic builds off"],["blog","Automatic builds on"]],"registration readback");
  ok(!JSON.stringify(flow.state()).includes("hidden"),"extra properties omitted");
  await act("cancel");
  same(flow.state().items,[],"website inventory is separate");
});
