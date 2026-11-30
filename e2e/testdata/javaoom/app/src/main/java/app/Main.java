package app;

@gen.Hungry(marker = "MARKER")
public class Main {
    public static void main(String[] args) {
        System.out.println("fed at " + generated.Fed.HEAP);
    }
}
