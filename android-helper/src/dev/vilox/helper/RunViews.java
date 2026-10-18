package dev.vilox.helper;

import android.content.Context;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/** The phone and Studio share a quiet blue/neutral visual vocabulary. */
final class RunViews {
    static final int INK=Color.rgb(37,48,68), MUTED=Color.rgb(113,128,150), BLUE=Color.rgb(53,99,213), CANVAS=Color.rgb(245,247,250), LINE=Color.rgb(227,232,239);
    private final Context context;
    RunViews(Context context){this.context=context;}
    int dp(int value){return Math.round(value*context.getResources().getDisplayMetrics().density);}
    GradientDrawable background(int color,int radius){GradientDrawable result=new GradientDrawable();result.setColor(color);result.setCornerRadius(dp(radius));return result;}
    TextView text(String value,int size,int color,boolean bold){TextView result=new TextView(context);result.setText(value);result.setTextSize(size);result.setTextColor(color);result.setLineSpacing(dp(3),1);if(bold)result.setTypeface(Typeface.DEFAULT,Typeface.BOLD);return result;}
    LinearLayout vertical(){LinearLayout result=new LinearLayout(context);result.setOrientation(LinearLayout.VERTICAL);return result;}
    void gap(LinearLayout parent,int value){parent.addView(new View(context),new LinearLayout.LayoutParams(1,dp(value)));}
    LinearLayout card(LinearLayout parent,String title,String description){
        LinearLayout result=vertical();result.setPadding(dp(16),dp(16),dp(16),dp(16));GradientDrawable shape=background(Color.WHITE,12);shape.setStroke(dp(1),LINE);result.setBackground(shape);
        LinearLayout.LayoutParams layout=new LinearLayout.LayoutParams(-1,-2);layout.bottomMargin=dp(14);parent.addView(result,layout);
        if(title!=null){result.addView(text(title,16,INK,true));gap(result,8);}if(description!=null){result.addView(text(description,12,MUTED,false));gap(result,12);}return result;
    }
    Button action(String label,boolean primary,View.OnClickListener listener){
        Button button=new Button(context);button.setText(label);button.setTextSize(14);button.setAllCaps(false);button.setMinHeight(dp(48));button.setPadding(dp(12),dp(8),dp(12),dp(8));
        int[][] states={new int[]{android.R.attr.state_enabled},new int[]{}};
        button.setTextColor(new ColorStateList(states,new int[]{primary?Color.WHITE:BLUE,MUTED}));
        button.setBackgroundTintList(new ColorStateList(states,new int[]{primary?BLUE:Color.rgb(235,241,253),Color.rgb(238,241,246)}));button.setOnClickListener(listener);return button;
    }
    TextView fact(LinearLayout parent,String label){
        TextView caption=text(label,11,MUTED,false),value=text("—",14,INK,false);parent.addView(caption);gap(parent,3);parent.addView(value);gap(parent,12);return value;
    }
}
