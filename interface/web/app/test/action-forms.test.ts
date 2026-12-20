import { ok, same, test } from "./harness";
import { fakeApi, fakePorts, rows, settled } from "./fakes";
import { generatedRuntime } from "../src/flow/load-generated";
import { generatedFlow } from "../src/flow/generated";
import { PAUSE_MS } from "../src/flow/gate";
import { httpApi, render } from "../src/http/api";
import { show } from "../src/flow/flow";
import { plain } from "../src/draw/plain/plain";
import { stage, unstage, viewOf } from "./fixtures";
import apps from "../src/builtin/apps.json";

const version = "2026.2 (Dec)", body = "Public terms 👋\n\nPreserve   spacing.\nUse \"A\" <b>plain text</b>.";
const existing = "Current document\n" + "Line one.\n".repeat(9) + "Final line.";
const reference = "Case-01.test";
const documents = ["publishTerms","publishMapPolicy","publishPriceSheet"];
const attestations = ["recordTerms","recordSignedTerms","recordFollowUp","followUpFailed"];
const reviewLists = ["reviewWork","reviewFollowup","declinedReviews","removedReviews"];
const scope = {accountId:"self", siteId:"web"};

async function controls(width:number,section:string,operation:string,detail=false) {
  const clock = fakePorts().clock;
  const writes:string[]=[];
  const record = {id:operation,label:"Review this action",note:"Check the result."};
  const data = {account:"self", member:true, enabled:true};
  const reads = fakeApi({
    myAccounts: () => rows({sessionAccountId:data.account,accounts:data.member ? [{accountId:data.account}] : []}),
    deployableInventory: rows({records:[{id:"web",label:"Example"}]}),
    deployableDetails: rows({id:"web",hostname:"shop.example",sections:[section,"unlisted"]}),
    deployableSection: args => rows({id:"web", section, hostname:"shop.example",
      ...(section==="wholesale"?{facts:[{id:"document",label:"Current",note:existing}]}:{}),
      revision:args.selection?"inspected":"initial",
      ...(args.selection?{subject:"Selected record text"}:{}),
      ...(reviewLists.includes(section) && !args.selection && !args.after
        ? {next:args.searchKey?"f."+"0".repeat(64)+".page2":"page2"}:{}),
      records:detail&&!args.selection?[{id:"item",label:"Item",note:"Open"}]:data.enabled?[record]:[],
    }),
  });
  // Exercise the production request renderer and response decoder. Only the
  // final HTTP send is replaced, so a transport refusal cannot look like a write.
  const transport=httpApi("https://api.example.test",()=>undefined,async()=>({ok:true,value:{}}),{
    fetch:async(_,init)=>{
      writes.push(JSON.parse(String(init?.body)).query);
      return Response.json({result:{data:[{id:"web",applied:operation,...(operation==="exportReviews"?{document:JSON.stringify({format:"memql.reviews.export/v1",reviews:["private-example"]})}:{})}]}});
    }
  });
  const call=reads.call;
  reads.call=(name,args)=>name==="deployableChange"?transport.call(name,args):call(name,args);
  const flow=generatedFlow(generatedRuntime,apps[0]!,reads,{openHome(){},signOut(){}},{clock});
  await settled();
  const host=stage(width);
  const drawing=show(plain,host,viewOf("deployables/sites",0,"quiet","neutral"),flow);
  const click=async(action:string,item?:string)=>{
    clock.advance(PAUSE_MS);
    const selector=item?`[data-item="${item}"] [data-item-action="${action}"]`:`[data-action="${action}"]`;
    const button=host.querySelector<HTMLButtonElement>(selector);
    ok(button,"missing offered action "+selector);
    button.click();
    await settled();
    ok(host.scrollWidth<=host.clientWidth,"form and reviewed text fit at width "+width);
  };
  const close=()=>{drawing.destroy();flow.dispose?.();unstage()};
  try{
    await click("inspect","web");
    same(flow.state().items?.map(i=>i.id),[section],"authorized, declared sections only");
    await click("explore",section);
    if(detail) await click("choose","item");
    return {clock,click,host,flow,writes,close,data,reads};
  }catch(e){close();throw e}
}

for(const width of [375,1120])test("generated document review and exact HTTP write at "+width,async()=>{
  for(const operation of documents){
    const {click,host,flow,writes,close}=await controls(width,"wholesale",operation);
    try{
      await click("choose",operation);
      same(flow.state().step,"form","input required");
      const label=host.querySelector<HTMLInputElement>("#version");
      const content=host.querySelector<HTMLTextAreaElement>("textarea#body");
      ok(label && content,"version and multiline content");
      ok(!host.querySelector("#entry,#reference"),"unrelated controls omitted");
      await click("prepare");
      same(host.querySelectorAll('[aria-invalid="true"]').length,2,"both required");
      ok(document.activeElement===label,"focus first problem");
      label.value=version;
      content.value="👋".repeat(1025);
      await click("prepare");
      ok(document.activeElement===content && content.hasAttribute("aria-invalid"),"UTF-8 byte limit");
      content.value=body;
      content.dispatchEvent(new Event("input",{bubbles:true}));
      ok(!content.hasAttribute("aria-invalid"),"inline problem clears");
      const enter=new KeyboardEvent("keydown",{key:"Enter",bubbles:true,cancelable:true});
      content.dispatchEvent(enter);
      ok(!enter.defaultPrevented && flow.state().step==="form","Enter inserts a line");
      await click("prepare");
      same(flow.state().step,"review","review before sending");
      const preview=[...host.querySelectorAll("dd")].find(node=>node.textContent?.includes(body));
      ok(preview && preview.textContent?.includes(version) && !preview.querySelector("b"),"plain text preserved");
      same(getComputedStyle(preview).whiteSpace,"pre-wrap","line breaks and spaces visible");
      await click("revise");
      same(host.querySelector<HTMLTextAreaElement>("textarea")?.value,body,"edit exact draft");
      await click("prepare");
      same(writes,[],"no write on revision");
      await click("apply");
      same(flow.state().step,"details","successful readback");
      same(writes,[render("builtin","deployableChange",{...scope,section:"wholesale",operation,revision:"initial",versionKey:version,documentKey:body})],"one exact write");
      ok(writes[0]!.includes(JSON.stringify(body)) && !JSON.stringify(flow.state()).includes("Public terms"),"escaped in transport and cleared after sending");
    }finally{close()}
  }
});

test("read-only document facts stay fully readable in compact tiles",async()=>{
  const {host,close}=await controls(375,"wholesale","publishTerms");
  try{
    host.dataset.collection="tiles";
    const text=host.querySelector<HTMLElement>('[data-item="fact.document"] .mi-note');
    ok(text && text.textContent===existing && text.scrollHeight<=text.clientHeight+1,"full document visible");
    same(getComputedStyle(text).whiteSpace,"pre-wrap","document line breaks preserved");
  }finally{close()}
});

test("evidence forms require a non-contact reference on the exact inspected record",async()=>{
  for(const section of ["applications","wholesaleWork","accessPending","accessFailed"]) for(const operation of attestations){
    const {click,host,flow,writes,close}=await controls(375,section,operation,true);
    try{
      await click("choose",operation);
      const field=host.querySelector<HTMLInputElement>("#reference");
      ok(field && host.querySelectorAll("input,textarea").length===1,"only evidence");
      field.value="address@example.test";
      await click("prepare");
      ok(field.hasAttribute("aria-invalid")&&document.activeElement===field,"refuses email");
      field.value=reference;
      await click("prepare");
      ok(host.textContent?.includes("Selected record text") && host.textContent.includes(reference),"inspect evidence in context");
      await click("cancel");
      same(writes,[],"no write on cancel");
      await click("choose",operation);
      const fresh=host.querySelector<HTMLInputElement>("#reference")!;
      same(fresh.value,"","discarded draft");
      fresh.value=reference;
      await click("prepare");
      await click("apply");
      same(flow.state().step,"details","successful readback");
      same(writes,[render("builtin","deployableChange",{...scope,section,selection:"item",operation,revision:"inspected",evidenceKey:reference})],"scoped change");
    }finally{close()}
  }
});

test("generated review queues, readiness and fieldless changes remain reviewable",async()=>{
  for(const [section,operation,detail] of [
    ...reviewLists.map(s=>[s,"resolveFollowup",true] as const),["reviewSettings","hideReviews",false],
    ["wholesale","requireTerms",false],["wholesale","waiveTerms",false],["wholesale","enableFollowUp",false],["wholesale","disableFollowUp",false],
  ] as const){
    const {click,host,flow,writes,close}=await controls(375,section,operation,detail);
    try{
      await click("choose",operation);
      if(detail)ok(host.textContent?.includes("Selected record text"),"current subject");
      await click("apply");
      same(flow.state().step,"details","refresh site after leaving a resolved queue");
      same(writes,[render("builtin","deployableChange",{...scope,section,...(detail?{selection:"item"}:{}),operation,revision:detail?"inspected":"initial"})],"confirmed offered choice");
    }finally{close()}
  }
});

test("priority queues use neutral page labels across different kinds of work",async()=>{
  const {click,host,close}=await controls(375,"reviewWork","resolveFollowup",true);
  try{
    await click("parent");
    same(host.querySelector('[data-item-action="older"]')?.textContent,"Next","continue in priority order");
    await click("older",":pages");
    same(host.querySelector('[data-item-action="newest"]')?.textContent,"First","restart the queue");
  }finally{close()}
});

test("follow-up search and ordered pages lead to the selected reason and exact revision",async()=>{
  const section="reviewFollowup", operation="askToFix.incomplete";
  const {click,host,flow,writes,close,reads}=await controls(375,section,operation,true);
  try{
    await click("parent");
    const field=host.querySelector<HTMLInputElement>("#search");
    ok(field,"search available");
    field.value="Product A";
    await click("search");
    const newer=host.querySelector('[data-item-action="older"]');
    same(newer?.textContent,"Newer","oldest first");
    await click("older",":pages");
    ok(reads.calls.at(-1)?.includes('searchKey: "Product A", after: "f.'),"bound filter and page");
    await click("choose","item");
    await click("choose",":group.askToFix");
    ok(host.textContent?.includes("Selected record text"),"record still visible with reasons");
    await click("choose",operation);
    same(flow.state().step,"review","confirm reason");
    await click("apply");
    same(writes,[render("builtin","deployableChange",{...scope,section,selection:"item",operation,revision:"inspected"})],"only reviewed reason and current record");
  }finally{close()}
});

test("domain changes use the same declarative form and preserve the hostname contract",async()=>{
  const {click,host,writes,close}=await controls(375,"domains","addDomain");
  try{
    await click("choose","addDomain");
    const field=host.querySelector<HTMLInputElement>("#entry");
    ok(field && host.querySelectorAll("input,textarea").length===1,"only hostname");
    field.value="store.example.test";
    await click("prepare");
    await click("apply");
    same(writes,[render("builtin","deployableChange",{...scope,section:"domains",operation:"addDomain",revision:"initial",entry:field.value})],"legacy arguments");
  }finally{close()}
});

test("form changes cannot cross accounts",async()=>{
  const {click,flow,writes,close,data,clock}=await controls(375,"wholesale","publishTerms");
  try{
    await click("choose","publishTerms");
    await flow.act("prepare",{body:"bad\r",version,reference:"forged"});
    same(flow.state().step,"form","invalid text blocked even without drawing");
    await flow.act("prepare",{body,version,reference:"forged"});
    same(flow.state().step,"review","valid fields");
    data.account="other";
    await click("apply");
    same(flow.state().step,"problem","account changed");
    same(flow.state().facts,{},"no stale text");
    clock.advance(PAUSE_MS);await flow.act("apply");
    same(writes,[],"never wrote");
  }finally{close()}
});

test("membership loss blocks the reviewed write even if the session account stays the same",async()=>{
  const {click,flow,writes,close,data}=await controls(375,"wholesale","publishTerms");
  try{
    await click("choose","publishTerms");
    await flow.act("prepare",{body,version});
    same(flow.state().step,"review","ready to confirm");
    data.member=false;
    await click("apply");
    same(flow.state().step,"problem","membership lost");
    same(writes,[],"no write");
  }finally{close()}
});

test("the request renderer confines quoted document content to declared actions",()=>{
  const command={...scope,section:"wholesale",operation:"publishTerms",revision:"reviewed",versionKey:version,documentKey:body};
  const ref={...scope,section:"applications",operation:"recordTerms",revision:"row",selection:"chosen",evidenceKey:reference};
  ok(render("builtin","deployableChange",{...command,documentKey:"é".repeat(2048)}).includes("é"),"full byte allowance");
  for(const args of [
    {...command,entry:"extra"},{...command,selection:"row"},{...command,operation:"configure"},{...command,section:"settings"},{...command,versionKey:"v "},
    {...command,versionKey:"v".repeat(61)}, {...command,evidenceKey:reference},
    {...ref,selection:""},{...ref,operation:"approve"},{...ref,evidenceKey:"a".repeat(65)},{...ref,evidenceKey:"other@example.test"},
    ...["","👋".repeat(1025),"tab\there","\rdraft","bad\rhere","bad\u2028here","unsafe\u2066","\ud800","\ud800\n\udc00","start ","\uFFFD"].map(documentKey=>({...command,documentKey})),
  ]){
    let refused=false;
    try{render("builtin","deployableChange",args)}catch(e){refused=true;ok(!String(e).includes("Public terms"),"no payload in error")}
    ok(refused,"bad or out-of-scope input declined");
  }
});

for(const width of [375,1120])test("generated visitor pass stays local and appears once at "+width,async()=>{
  const {host,flow,writes,click,close}=await controls(width,"siteAccess","issueAccess",true);
  try{
    await click("choose","issueAccess");
    await click("prepare");
    same(host.querySelectorAll('[aria-invalid="true"]').length,2,"label and duration required, optional reference");
    host.querySelector<HTMLInputElement>("#version")!.value="Trial";
    const minutes=host.querySelector<HTMLInputElement>("#pass-minutes")!;
    minutes.value="527041";
    await click("prepare");
    ok(minutes.hasAttribute("aria-invalid"),"366 day limit");
    minutes.value="90";
    await click("prepare");
    same(flow.state().step,"review","confirm first");
    same(writes.length,0,"no issuance yet");
    await click("apply");
    const note=host.querySelector<HTMLElement>('[data-item="fact.code"] .mi-note');
    const raw=note?.textContent??"";
    ok(/^[a-f0-9]{64}$/.test(raw) && note && note.scrollHeight<=note.clientHeight+1,"copyable code shown once");
    same(writes.length,1,"single issue");
    const hash=Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256",new TextEncoder().encode(raw))),b=>b.toString(16).padStart(2,"0")).join("");
    ok(writes[0]!.includes(hash)&&!writes[0]!.includes(raw),"only digest sent");
    await click("parent");
    ok(!JSON.stringify(flow.state()).includes(raw)&&!host.textContent?.includes(raw),"cleared on exit");
  }finally{close()}
});

test("review file requires confirmation and never enters rendered facts",async()=>{
 const create=URL.createObjectURL, revoke=URL.revokeObjectURL, clickLink=HTMLAnchorElement.prototype.click;
 let file="", content:Blob|undefined;
 const {click,host,close,writes}=await controls(375,"reviewSettings","exportReviews");
 try{
   URL.createObjectURL=(value)=>{if(value instanceof Blob)content=value;return "blob:test"};
   HTMLAnchorElement.prototype.click=function(){file=this.download};
   await click("choose","exportReviews");
   same(file,"","no early download");
   await click("cancel");
   same(writes,[],"cancel stays private");
   await click("choose","exportReviews");
   await click("apply");
   same(file,"reviews.json","local file");
   ok(content && (await content.text()).includes("private-example"),"export returned");
   ok(!host.textContent?.includes("private-example"),"data absent from page");
 }finally{URL.createObjectURL=create;URL.revokeObjectURL=revoke;HTMLAnchorElement.prototype.click=clickLink;close()}
});
