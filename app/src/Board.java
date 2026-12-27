package date.nmsl.orbit;

import android.app.*;
import android.os.*;
import android.graphics.*;
import android.graphics.drawable.*;
import android.text.*;
import android.text.style.*;
import android.view.*;
import android.widget.*;
import android.window.OnBackInvokedCallback;
import android.window.OnBackInvokedDispatcher;
import com.whl.quickjs.android.QuickJSLoader;
import com.whl.quickjs.wrapper.QuickJSContext;
import org.json.*;
import java.io.*;
import java.net.*;
import java.util.concurrent.*;
import java.time.*;
import java.time.format.DateTimeFormatter;

public class Board extends Activity {
 static final int SAGE=0xffa4b8b2,DIM=0xff9ca3a3,WHITE=0xffd1d5d5,CARD=0xff171a1b;
 final ExecutorService worker=Executors.newSingleThreadExecutor(),parser=Executors.newSingleThreadExecutor();
 JSONArray data=new JSONArray();
 ScrollView page,feed;
 LinearLayout column;
 TextView status,stamp;
 final Handler clock=new Handler(Looper.getMainLooper());
 boolean auto,resumed;
 long lastSuccess;
 volatile boolean polling;
 volatile HttpURLConnection live;
 final Runnable tick=new Runnable(){
  public void run(){
   if(!canPoll())return;
   if(!loading)fetch(limit,false,true);
   clock.postDelayed(this,30000);
  }
 };
 boolean canPoll(){
  return auto&&resumed&&!detail&&hasWindowFocus()&&getSystemService(PowerManager.class).isInteractive();
 }
 void schedule(){
  clock.removeCallbacks(tick);
  if(canPoll())clock.postDelayed(tick,30000);
  else if(polling){
   polling=false;requestId++;loading=false;
   HttpURLConnection c=live;
   if(c!=null)new Thread(c::disconnect).start();
   status.setEnabled(true);status.setText("↻  刷新");
  }
 }
 protected void onResume(){
  super.onResume();resumed=true;Sync.visible=true;
  if(auto&&!loading&&cache.lastModified()>lastSuccess){
   worker.execute(()->{
    try{
     long updated=cache.lastModified();
     JSONArray fresh=new JSONArray(read(new FileInputStream(cache),300000));
     runOnUiThread(()->{
      if(isDestroyed()||updated<=lastSuccess||loading)return;
      Runnable update=()->{
       lastSuccess=updated;data=fresh;limit=12;list(feed.getScrollY());
      };
      if(detail)pendingFeed=update;else update.run();
     });
    }catch(Exception ignored){}
   });
  }else if(auto&&!detail&&!loading&&System.currentTimeMillis()-lastSuccess>=30000)fetch(limit,false);
  schedule();
 }
 protected void onPause(){resumed=false;Sync.visible=false;schedule();super.onPause();}
 public void onWindowFocusChanged(boolean focus){super.onWindowFocusChanged(focus);schedule();}
 void showTime(){
  if(lastSuccess==0){stamp.setText("尚未刷新");return;}
  ZonedDateTime time=Instant.ofEpochMilli(lastSuccess).atZone(ZoneId.systemDefault());
  String pattern=time.toLocalDate().equals(LocalDate.now())?"HH:mm:ss":"MM/dd HH:mm";
  stamp.setText("刷新于 "+time.format(DateTimeFormatter.ofPattern(pattern)));
 }
 int width,limit=12;
 volatile int token;
 float edgeX=-1,edgeY;
 boolean loading,detail;
 int requestId;
 Runnable pendingFeed;
 File cache;
 Object callback;
 int dp(float n){return Math.round(n*getResources().getDisplayMetrics().density);}
 protected void onCreate(Bundle state){
  super.onCreate(state);
  width=getResources().getDisplayMetrics().widthPixels;
  cache=new File(getCacheDir(),"latest.json");
  auto=Sync.enabled(this);if(auto)Sync.configure(this,true);
  lastSuccess=cache.lastModified();
  if(Build.VERSION.SDK_INT>=33)registerBack();
  list(0);
  worker.execute(()->{
   try{
    JSONArray old=new JSONArray(read(new FileInputStream(cache),300000));
    runOnUiThread(()->{if(!isDestroyed()&&!detail&&data.length()==0){data=old;list(0);}});
   }catch(Exception ignored){}
  });
  fetch(12,false);
 }
 @android.annotation.TargetApi(33) void registerBack(){
  OnBackInvokedCallback cb=this::back;callback=cb;
  getOnBackInvokedDispatcher().registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT,cb);
 }
 public void onBackPressed(){back();}
 void back(){
  if(!detail){finish();return;}
  detail=false;token++;schedule();
  if(pendingFeed!=null){Runnable update=pendingFeed;pendingFeed=null;update.run();return;}
  page=feed;setContentView(page);page.requestFocus();
 }
 protected void onDestroy(){clock.removeCallbacks(tick);token++;worker.shutdownNow();parser.shutdownNow();super.onDestroy();}
 public boolean dispatchTouchEvent(MotionEvent e){
  if(e.getActionMasked()==MotionEvent.ACTION_DOWN){
   edgeX=e.getX()<width*.12f?e.getX():-1;edgeY=e.getY();
  }
  if(e.getActionMasked()==MotionEvent.ACTION_UP&&edgeX>=0&&e.getX()-edgeX>width*.39f&&Math.abs(e.getY()-edgeY)<width*.22f){
   e.setAction(MotionEvent.ACTION_CANCEL);super.dispatchTouchEvent(e);back();return true;
  }
  return super.dispatchTouchEvent(e);
 }
 public boolean dispatchGenericMotionEvent(MotionEvent e){
  if(e.getAction()==MotionEvent.ACTION_SCROLL&&e.isFromSource(InputDevice.SOURCE_ROTARY_ENCODER)){
   page.scrollBy(0,Math.round(-e.getAxisValue(MotionEvent.AXIS_SCROLL)*dp(42)));return true;
  }
  return super.dispatchGenericMotionEvent(e);
 }
 static String read(InputStream stream,int cap)throws IOException{
  try(InputStream in=stream;ByteArrayOutputStream out=new ByteArrayOutputStream()){
   byte[] buf=new byte[8192];int n;
   while((n=in.read(buf))!=-1){
    if(out.size()+n>cap)throw new IOException();out.write(buf,0,n);
   }
   return out.toString("UTF-8");
  }
 }
 void fetch(int count){fetch(count,true);}
 void feedback(int id,boolean success){
  TextView label=status;
  label.setTextColor(success?SAGE:0xffc5a7a1);
  label.setText(success?"✓  刷新成功":"刷新失败");
  clock.postDelayed(()->{
   if(id==requestId&&label==status){
    label.setTextColor(SAGE);
    label.setText("↻  刷新");
   }
  },2500);
 }
 void fetch(int count,boolean manual){
  fetch(count,manual,false);
 }
 void fetch(int count,boolean manual,boolean periodic){
  if(loading)return;loading=true;
  JSONArray previous=data;
  polling=periodic;
  int id=++requestId;
  boolean more=count>limit;
  status.setEnabled(false);status.setTextColor(SAGE);
  status.setText("刷新中…");
  worker.execute(()->{
   HttpURLConnection c=null;
   try{
    c=Sync.connect(count);
    if(periodic){live=c;if(!polling)return;}
    JSONArray result=Sync.load(c,count);
    if(periodic&&!polling)return;
    long received=System.currentTimeMillis();
    boolean unchanged=periodic&&result.length()==previous.length()&&result.toString().equals(previous.toString());
    Sync.save(cache,result,received,unchanged);
    runOnUiThread(()->{
     if(id!=requestId||isDestroyed())return;
     polling=false;loading=false;lastSuccess=received;
     if(unchanged){
      showTime();status.setEnabled(true);
      status.setText("↻  刷新");return;
     }
     int pos=more||detail||periodic?feed.getScrollY():0;
     Runnable update=()->{
      data=result;limit=count;list(pos);
      if(!manual)return;
      if(more){Toast.makeText(this,"加载成功",Toast.LENGTH_SHORT).show();return;}
      feedback(id,true);
     };
     if(detail)pendingFeed=update;else update.run();
    });
   }catch(Exception ex){runOnUiThread(()->{
    if(id!=requestId||isDestroyed())return;
    polling=false;loading=false;
    status.setEnabled(true);
    if(more){
     status.setText("↻  刷新");
     Toast.makeText(this,"加载失败，请重试",Toast.LENGTH_SHORT).show();return;
    }
    feedback(id,false);
   });}finally{if(periodic)live=null;if(c!=null)c.disconnect();}
  });
 }
 GradientDrawable shape(int color,int radius){
  GradientDrawable g=new GradientDrawable();g.setCornerRadius(dp(radius));g.setColor(color);return g;
 }
 TextView text(CharSequence s,int sp,int color){
  TextView v=new TextView(this);v.setText(s);v.setTextSize(sp);v.setTextColor(color);
  v.setIncludeFontPadding(false);v.setLineSpacing(dp(1),1.04f);
  v.setBreakStrategy(Layout.BREAK_STRATEGY_SIMPLE);return v;
 }
 void add(View v,int gap){
  LinearLayout.LayoutParams lp=new LinearLayout.LayoutParams(-1,-2);lp.topMargin=dp(gap);column.addView(v,lp);
 }
 void action(View v,int color,View.OnClickListener click){
  v.setBackground(new RippleDrawable(android.content.res.ColorStateList.valueOf(0x1caebbb8),shape(color,18),null));
  v.setOnClickListener(click);v.setMinimumHeight(dp(36));
 }
 TextView button(String s,View.OnClickListener click){
  TextView v=text(s,13,SAGE);v.setGravity(Gravity.CENTER);action(v,0xff222928,click);
  add(v,6);return v;
 }
 void screen(){
  page=new ScrollView(this);page.setBackgroundColor(Color.BLACK);page.setVerticalScrollBarEnabled(false);
  column=new LinearLayout(this);column.setOrientation(1);
  int side=width/10;column.setPadding(side,width/24,side,width/4);
  page.addView(column,new ScrollView.LayoutParams(-1,-2));setContentView(page);
  TextClock systemTime=new TextClock(this);
  systemTime.setFormat12Hour("h:mm a");systemTime.setFormat24Hour("HH:mm");
  systemTime.setTextColor(DIM);systemTime.setTextSize(12);
  systemTime.setGravity(Gravity.CENTER);systemTime.setIncludeFontPadding(false);
  add(systemTime,0);
  page.setFocusableInTouchMode(true);page.requestFocus();
 }
 String meta(JSONObject o){
  String date=o.optString("created_at");
  try{date=Instant.parse(date).atZone(ZoneId.systemDefault()).format(DateTimeFormatter.ofPattern("MM/dd  HH:mm"));}catch(Exception e){date="";}
  return "#"+o.optLong("id")+"    "+date;
 }
 void styleControl(TextView v){
  v.setPadding(dp(3),0,dp(3),0);v.setGravity(Gravity.CENTER);
  v.setSingleLine(true);v.setIncludeFontPadding(false);
  v.setAutoSizeTextTypeUniformWithConfiguration(10,13,1,android.util.TypedValue.COMPLEX_UNIT_SP);
  v.setBackgroundTintList(null);v.setTextColor(WHITE);
  boolean enabled=v instanceof ToggleButton&&auto;
  GradientDrawable bg=shape(enabled?0xff293331:0xff212525,24);
  if(enabled)bg.setStroke(dp(1),0xff586762);
  v.setBackground(new RippleDrawable(android.content.res.ColorStateList.valueOf(0x1caebbb8),bg,null));
 }
 void list(int y){
  screen();feed=page;
  TextView title=text("TinyBoard",18,WHITE);title.setGravity(17);
  title.setTypeface(Typeface.create("sans-serif-medium",Typeface.NORMAL));
  title.setCompoundDrawables(getDrawableIcon(),null,null,null);
  title.setCompoundDrawablePadding(dp(4));
  LinearLayout header=new LinearLayout(this);header.setGravity(17);header.addView(title);add(header,2);
  stamp=text("",11,DIM);stamp.setGravity(17);showTime();add(stamp,2);
  LinearLayout controls=new LinearLayout(this);controls.setGravity(17);
  int each=(contentWidth()-dp(8))/2;
  status=text(loading?"刷新中…":"↻  刷新",13,WHITE);
  status.setOnClickListener(v->fetch(12));styleControl(status);
  status.setEnabled(!loading);
  status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
  controls.addView(status,each,dp(44));
  ToggleButton toggle=new ToggleButton(this);
  toggle.setTextOn("自动 · 30秒");toggle.setTextOff("自动 · 关");
  toggle.setChecked(auto);toggle.setText(auto?toggle.getTextOn():toggle.getTextOff());
  toggle.setTypeface(Typeface.DEFAULT);toggle.setLetterSpacing(0);
  toggle.setStateListAnimator(null);toggle.setElevation(0);
  styleControl(toggle);toggle.setContentDescription("每 30 秒自动刷新");
  LinearLayout.LayoutParams right=new LinearLayout.LayoutParams(each,dp(44));
  right.leftMargin=dp(8);controls.addView(toggle,right);add(controls,7);
  toggle.setOnCheckedChangeListener((v,on)->{
   auto=on;styleControl(toggle);
   Sync.prefs(this).edit().putBoolean("auto",on).apply();Sync.configure(this,on);schedule();
  });
  for(int i=0;i<data.length();i++){
   JSONObject o=data.optJSONObject(i);if(o==null)continue;
   LinearLayout card=new LinearLayout(this);card.setOrientation(1);card.setPadding(dp(13),dp(9),dp(13),dp(11));
   LinearLayout info=new LinearLayout(this);info.setGravity(Gravity.CENTER_VERTICAL);
   info.addView(text("#"+o.optLong("id"),11,SAGE));
   TextView when=text(meta(o).replaceFirst("^#\\d+\\s*",""),11,DIM);
   when.setGravity(Gravity.END);info.addView(when,new LinearLayout.LayoutParams(0,-2,1));card.addView(info);
   String body=o.optString("content").trim();body=body.substring(0,Math.min(200,body.length())).replaceAll("(?m)^#+\\s*|\\*\\*|~~|\\x60","").replaceAll("\\s+"," ");
   String first=o.optString("content").trim().split("\n",2)[0].replaceFirst("^#+\\s*","").replace("**","").trim();
   boolean heading=first.length()>0&&first.length()<=22&&body.startsWith(first)&&body.length()>first.length();
   if(heading){
    TextView label=text(first,15,WHITE);label.setTypeface(Typeface.DEFAULT_BOLD);
    label.setPadding(0,dp(4),0,0);card.addView(label);body=body.substring(first.length()).trim();
   }
   body=body.replaceAll("(?s)\\$\\$.*?\\$\\$","〔公式〕").replaceAll("\\$([^$]+)\\$","$1").replace("$$","").trim();
   TextView t=text(body,heading?13:15,heading?DIM:WHITE);t.setPadding(0,dp(4),0,0);t.setMaxLines(heading?2:3);t.setEllipsize(TextUtils.TruncateAt.END);card.addView(t);
   if(!o.optString("author","").isEmpty())card.addView(text(o.optString("author"),11,DIM));
   action(card,CARD,v->open(o));add(card,8);
  }
  if(data.length()>=limit&&limit<100)button("更早留言",v->fetch(Math.min(100,limit+12)));
  else if(data.length()>0){TextView v=text(limit==100?"已显示最近 100 条":"已读到最早留言",12,DIM);v.setGravity(17);add(v,14);}
  if(!loading&&data.length()==0){TextView empty=text("暂无留言",13,DIM);empty.setGravity(17);add(empty,14);}
  ScrollView target=page;target.post(()->target.scrollTo(0,y));
 }
 Drawable getDrawableIcon(){
  Drawable d=getDrawable(getApplicationInfo().icon);d.setBounds(0,0,dp(20),dp(20));return d;
 }
 void open(JSONObject o){
  detail=true;schedule();int id=++token;screen();
  TextView head=text(meta(o),11,DIM);head.setGravity(17);add(head,4);
  String body=o.optString("content");
  if(!o.optString("author","").isEmpty())add(text(o.optString("author"),12,SAGE),5);
  TextView wait=text("正在排版…",14,SAGE);wait.setGravity(17);add(wait,14);
  parser.execute(()->{
   if(token!=id)return;
   try{
    QuickJSLoader.init();
    String result;
    try(QuickJSContext js=QuickJSContext.create()){
     js.setMemoryLimit(16*1024*1024);
     js.setMaxStackSize(512*1024);
     for(String file:new String[]{"marked.umd.js","katex.min.js","read.js"}){
      if(file.startsWith("katex")&&!body.contains("$"))continue;
      js.evaluate(read(getAssets().open(file),900000),file);
     }
     js.setProperty(js.getGlobalObject(),"messageSource",body);
     if(token!=id)return;
     result=(String)js.evaluate("read(messageSource)");
    }
    JSONArray blocks=new JSONArray(result);
    runOnUiThread(()->{
     if(token!=id)return;
     column.removeView(wait);
     try{
      if(blocks.length()==0||blocks.length()>350)throw new JSONException("size");
      for(int i=0;i<blocks.length();i++)render(blocks.getJSONArray(i));
      button("查看原文",v->raw(body));
      button("返回列表",v->back());
     }catch(Exception e){raw(body);}
    });
   }catch(Exception|LinkageError ex){
    android.util.Log.w("Orbit","Layout failed: "+ex.getClass().getSimpleName());
    runOnUiThread(()->{if(token==id)raw(body);});
   }
  });
 }
 void raw(String body){screen();add(text("Markdown 原文",12,SAGE),6);add(text(body,14,WHITE),8);button("返回列表",v->back());}
 SpannableStringBuilder runs(JSONArray items,float size,int available)throws JSONException{
  SpannableStringBuilder s=new SpannableStringBuilder();
  for(int i=0;i<items.length();i++){
   JSONArray run=items.getJSONArray(i);int start=s.length(),flags=run.getInt(1);
   String value=run.getString(0);if(value.isEmpty())continue;
   if(!run.isNull(2)){
    try{
     java.util.List<Formula> rows=Formula.lines(run.get(2),size,available);
     if(rows.size()>1&&s.length()>0)s.append("\n");
     for(int j=0;j<rows.size();j++){
      if(j>0)s.append("\n");
      int pos=s.length();s.append("\ufffc");
      s.setSpan(rows.get(j),pos,s.length(),33);
     }
     if(rows.size()>1&&i+1<items.length())s.append("\n");
     continue;
    }catch(Exception ignored){}
   }
   s.append(value);
   if((flags&3)!=0)s.setSpan(new StyleSpan(flags&3),start,s.length(),33);
   if((flags&4)!=0)s.setSpan(new TypefaceSpan("monospace"),start,s.length(),33);
   if((flags&8)!=0)s.setSpan(new StrikethroughSpan(),start,s.length(),33);
   if((flags&20)!=0)s.setSpan(new ForegroundColorSpan((flags&4)!=0?0xffbdb4a8:SAGE),start,s.length(),33);
  }
  return s;
 }
 int contentWidth(){return width-2*(width/10);}
 void table(JSONArray rows)throws JSONException{
  if(rows.length()==0)return;
  JSONArray titles=rows.getJSONArray(0);
  int cols=titles.length();if(cols==0)return;
  int cell=contentWidth()/cols-2*dp(4);
  boolean stack=cols>4||cell<dp(27);
  TextView probe=text("",13,WHITE);
  for(int i=0;i<rows.length()&&!stack;i++){
   JSONArray row=rows.getJSONArray(i);
   for(int j=0;j<cols;j++){
    JSONArray parts=row.getJSONArray(j);float measured=0;
    for(int k=0;k<parts.length();k++){
     JSONArray part=parts.getJSONArray(k);
     measured+=probe.getPaint().measureText(part.getString(0));
     if(!part.isNull(2)&&cols>2)stack=true;
    }
    if(measured>cell*1.6f)stack=true;
   }
  }
  for(int i=stack&&rows.length()>1?1:0;i<rows.length();i++){
   JSONArray cells=rows.getJSONArray(i);
   LinearLayout row=new LinearLayout(this);row.setOrientation(stack?1:0);
   row.setBackground(shape(i%2==0?CARD:0xff111314,8));
   if(stack)row.setPadding(dp(7),dp(4),dp(7),dp(4));
   for(int j=0;j<cols;j++){
    TextView t=text("",13,i==0?SAGE:WHITE);
    int max=stack?contentWidth()-2*dp(7):cell;
    SpannableStringBuilder body=new SpannableStringBuilder();
    if(stack&&i>0){
     body.append(runs(titles.getJSONArray(j),t.getTextSize(),max));
     if(body.length()>0){
      body.setSpan(new ForegroundColorSpan(SAGE),0,body.length(),33);
      body.append("  ");
     }
    }
    body.append(runs(cells.getJSONArray(j),t.getTextSize(),max));
    t.setText(body);
    if(stack){t.setPadding(0,dp(3),0,dp(3));row.addView(t,-1,-2);}
    else{t.setPadding(dp(4),dp(4),dp(4),dp(4));t.setGravity(17);
     row.addView(t,new LinearLayout.LayoutParams(0,-2,1));}
   }
   add(row,stack||i==0?6:1);
  }
 }
 void render(JSONArray block)throws JSONException{
  String type=block.getString(0);JSONArray items=block.getJSONArray(1);
  if(type.equals("line")){View line=new View(this);line.setBackgroundColor(0xff324441);line.setMinimumHeight(dp(1));add(line,10);return;}
  if(type.equals("table")){table(items);return;}
  boolean h=type.startsWith("h"),math=type.equals("math"),panel=math||type.equals("code");
  boolean major=type.equals("h1")||type.equals("h2");
  TextView t=text("",h?(major?17:15):panel?14:15,h&&!major?SAGE:type.equals("quote")?DIM:WHITE);
  if(major)t.setGravity(Gravity.CENTER);
  if(!h&&!panel)t.setLineSpacing(dp(2),1.05f);
  if(h)t.setTypeface(Typeface.DEFAULT_BOLD);
  if(panel){
   t.setPadding(dp(7),dp(7),dp(7),dp(7));t.setBackground(shape(0xff161a1a,10));
   if(math){t.setGravity(17);t.setLineSpacing(dp(4),1.04f);}
  }else if(type.equals("quote")){
   t.setPadding(dp(8),dp(5),dp(5),dp(5));t.setBackground(shape(CARD,8));
  }
  t.setText(runs(items,t.getTextSize(),contentWidth()-t.getPaddingLeft()-t.getPaddingRight()));
  add(t,h?11:8);
 }
}



