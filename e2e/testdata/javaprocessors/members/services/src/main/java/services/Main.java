package services;

@com.google.auto.service.AutoService(Runnable.class)
public class Main implements Runnable {
    @Override
    public void run() {
        System.out.print("one");
    }
}
