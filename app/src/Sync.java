package date.nmsl.orbit;

import android.app.job.*;
import android.content.*;
import android.os.*;
import org.json.*;
import java.io.*;
import java.net.*;

public final class Sync extends JobService {
 static final int JOB=30;
 static volatile boolean visible;
 static SharedPreferences prefs(Context context){
  return context.getSharedPreferences("Board",MODE_PRIVATE);
 }
 static boolean enabled(Context context){return prefs(context).getBoolean("auto",false);}
 static void configure(Context context,boolean on){
  JobScheduler scheduler=context.getSystemService(JobScheduler.class);
  if(!on){scheduler.cancel(JOB);return;}
  if(scheduler.getPendingJob(JOB)!=null)return;
  JobInfo info=new JobInfo.Builder(JOB,new ComponentName(context,Sync.class))
   .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
   .setPeriodic(15*60*1000L).setPersisted(true).build();
  scheduler.schedule(info);
 }
 static HttpURLConnection connect(int count)throws IOException{
  HttpURLConnection c=(HttpURLConnection)new URL("https://board.nmsl.date/api/messages?order=desc&limit="+count).openConnection();
  c.setConnectTimeout(7000);c.setReadTimeout(8000);c.setInstanceFollowRedirects(false);
  return c;
 }
 static JSONArray load(HttpURLConnection c,int count)throws Exception{
  if(c.getResponseCode()!=200)throw new IOException();
  JSONArray data=new JSONArray(Board.read(c.getInputStream(),2200000));
  if(data.length()>count)throw new IOException();
  for(int i=0;i<data.length();i++){
   JSONObject o=data.getJSONObject(i);o.getLong("id");
   if(o.getString("content").length()>10000)throw new IOException();
  }
  return data;
 }
 static synchronized void save(File file,JSONArray data,long time,boolean unchanged){
  if(unchanged&&file.setLastModified(time))return;
  File tmp=new File(file.getParentFile(),"latest.tmp");
  try{
   JSONArray saved=new JSONArray();
   for(int i=0;i<Math.min(data.length(),12);i++)saved.put(data.opt(i));
   try(FileOutputStream out=new FileOutputStream(tmp)){out.write(saved.toString().getBytes("UTF-8"));}
   tmp.setLastModified(time);
   tmp.renameTo(file);
  }catch(IOException ignored){}
 }
 volatile JobParameters current;
 volatile HttpURLConnection active;
 public boolean onStartJob(JobParameters job){
  if(visible||!enabled(this))return false;
  current=job;
  new Thread(()->{
   HttpURLConnection c=null;
   try{
    c=connect(12);active=c;
    if(current!=job||visible)return;
    JSONArray data=load(c,12);
    if(current==job&&!visible&&enabled(this)){
     save(new File(getCacheDir(),"latest.json"),data,System.currentTimeMillis(),false);
     android.util.Log.i("TinyBoard","Background cache updated");
    }
   }catch(Exception ignored){}finally{
    if(c!=null)c.disconnect();
    if(active==c)active=null;
    new Handler(Looper.getMainLooper()).post(()->{
     if(current==job){current=null;jobFinished(job,false);}
    });
   }
  },"TinyBoardSync").start();
  return true;
 }
 public boolean onStopJob(JobParameters job){
  current=null;
  HttpURLConnection c=active;
  if(c!=null)new Thread(c::disconnect).start();
  return false;
 }
}
